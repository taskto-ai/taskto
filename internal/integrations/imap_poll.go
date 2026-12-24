package integrations

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"taskto.ai/taskto/internal/inbound"
)

const (
	imapUIDWindow    = 1024
	imapDateBatch    = 256
	maxIMAPHeaders   = 64 << 10
	maxIMAPPollBytes = 32 << 20
)

var (
	errIMAPFetch              = errors.New("imap fetch failed")
	errIMAPMessageRejected    = errors.New("imap message exceeds limits or cannot be normalized")
	errIMAPReadLimit          = errors.New("imap session exceeded its read limit")
	errIMAPCredentialsRefused = errors.New("imap credentials refused")
)

type imapMailbox struct {
	UIDValidity uint32
	UIDNext     uint32
}

type imapDiscovery struct {
	UIDs []uint32
	Next uint32
}

type imapPollSession struct {
	client  *imapclient.Client
	cleanup func()
	mailbox imapMailbox
}

type imapReadBound struct {
	net.Conn
	left int
}

func (c *imapReadBound) Read(p []byte) (int, error) {
	if c.left == 0 {
		return 0, errIMAPReadLimit
	}
	n, err := c.Conn.Read(p[:min(len(p), c.left)])
	c.left -= n
	return n, err
}

func (c *imapCheckClient) openPoll(ctx context.Context, host, port, username, password, folder string) (*imapPollSession, error) {
	conn, cleanup, err := c.connect(ctx, host, port)
	if err != nil {
		return nil, errors.New("imap connection failed")
	}
	client := imapclient.New(&imapReadBound{Conn: conn, left: maxIMAPPollBytes}, nil)
	closeClient := func() {
		cleanup()
		_ = client.Close()
	}
	if err := client.Login(username, password).Wait(); err != nil {
		closeClient()
		if imapCredentialsRefused(err) {
			return nil, errIMAPCredentialsRefused
		}
		return nil, errors.New("imap login failed")
	}
	data, err := client.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || data.UIDValidity == 0 || data.UIDNext == 0 {
		closeClient()
		return nil, errors.New("imap mailbox could not be examined")
	}
	return &imapPollSession{client: client, cleanup: closeClient, mailbox: imapMailbox{UIDValidity: data.UIDValidity, UIDNext: uint32(data.UIDNext)}}, nil
}

func (s *imapPollSession) close() {
	_ = s.client.Logout().Wait()
	s.cleanup()
}

func (s *imapPollSession) discover(start uint32, since time.Time) (imapDiscovery, error) {
	if start == 0 {
		return imapDiscovery{}, errors.New("invalid uid")
	}
	if start >= s.mailbox.UIDNext {
		return imapDiscovery{Next: start}, nil
	}
	end := s.mailbox.UIDNext - 1
	if since.IsZero() && end-start >= imapUIDWindow {
		end = start + imapUIDWindow - 1
	}
	var set imap.UIDSet
	set.AddRange(imap.UID(start), imap.UID(end))
	data, err := s.client.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}, Since: since}, nil).Wait()
	if err != nil {
		return imapDiscovery{}, errors.New("imap search failed")
	}
	result := imapDiscovery{Next: end + 1}
	uids, ok := data.All.(imap.UIDSet)
	if !ok {
		return imapDiscovery{}, errors.New("invalid imap search result")
	}
	for _, span := range uids {
		first, last := uint32(span.Start), uint32(span.Stop)
		if first < start || last > end || first > last || (len(result.UIDs) > 0 && first <= result.UIDs[len(result.UIDs)-1]) {
			return imapDiscovery{}, errors.New("invalid imap search result")
		}
		for uid := first; uid <= last; uid++ {
			if len(result.UIDs) == imapUIDWindow {
				result.Next = uid
				return result, nil
			}
			result.UIDs = append(result.UIDs, uid)
		}
	}
	return result, nil
}

func (s *imapPollSession) arrivedSince(uids []uint32, at time.Time) ([]uint32, error) {
	arrived := make(map[uint32]time.Time, len(uids))
	for part := range slices.Chunk(uids, imapDateBatch) {
		var set imap.UIDSet
		for _, uid := range part {
			set.AddNum(imap.UID(uid))
		}
		found, err := s.client.Fetch(set, &imap.FetchOptions{UID: true, InternalDate: true}).Collect()
		if err != nil {
			return nil, errIMAPFetch
		}
		for _, message := range found {
			if message.UID == 0 {
				continue
			}
			if message.InternalDate.IsZero() {
				return nil, errIMAPFetch
			}
			arrived[uint32(message.UID)] = message.InternalDate
		}
	}
	first := at.Truncate(time.Second)
	return slices.DeleteFunc(slices.Clone(uids), func(uid uint32) bool {
		date, ok := arrived[uid]
		return !ok || date.Before(first)
	}), nil
}

func (s *imapPollSession) fetch(uid uint32, now time.Time) (inbound.Message, error) {
	if uid == 0 || uid >= s.mailbox.UIDNext {
		return inbound.Message{}, errors.New("invalid uid")
	}
	sizeResult, err := s.fetchFields(uid, &imap.FetchOptions{UID: true, RFC822Size: true}, 0)
	if err != nil || sizeResult.size < 0 {
		return inbound.Message{}, errIMAPFetch
	}
	opts := &imap.FetchOptions{UID: true}
	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: maxEmailBytes + 1}}
	limit := maxEmailBytes
	oversized := sizeResult.size > maxEmailBytes
	if oversized {
		limit = maxIMAPHeaders
		section.Specifier = imap.PartSpecifierHeader
		section.Partial.Size = maxIMAPHeaders + 1
		opts.BodyStructure = &imap.FetchItemBodyStructure{Extended: true}
	}
	opts.BodySection = []*imap.FetchItemBodySection{section}
	result, err := s.fetchFields(uid, opts, limit)
	if err != nil {
		return inbound.Message{}, err
	}
	if result.raw == nil {
		return inbound.Message{}, errIMAPFetch
	}
	if !oversized {
		if int64(len(result.raw)) != sizeResult.size {
			return inbound.Message{}, errIMAPFetch
		}
		message, err := parseEmail(bytes.NewReader(result.raw), s.mailbox.UIDValidity, uid, now)
		if err != nil {
			return inbound.Message{}, errIMAPMessageRejected
		}
		return message, nil
	}
	if result.structure == nil {
		return inbound.Message{}, errIMAPFetch
	}
	if !bytes.HasSuffix(result.raw, []byte("\r\n\r\n")) {
		return inbound.Message{}, errIMAPMessageRejected
	}
	message, err := mail.ReadMessage(bytes.NewReader(result.raw))
	if err != nil {
		return inbound.Message{}, errIMAPMessageRejected
	}
	attachments, err := imapAttachmentCount(result.structure)
	if err != nil {
		return inbound.Message{}, err
	}
	out := emailEnvelope(message.Header, s.mailbox.UIDValidity, uid, now)
	out.Body = "(message too large)"
	out.Attachments = attachments
	if err := out.Check(); err != nil {
		return inbound.Message{}, errIMAPMessageRejected
	}
	return out, nil
}

type imapFetchFields struct {
	size      int64
	raw       []byte
	structure imap.BodyStructure
}

func (s *imapPollSession) fetchFields(uid uint32, opts *imap.FetchOptions, limit int) (imapFetchFields, error) {
	cmd := s.client.Fetch(imap.UIDSetNum(imap.UID(uid)), opts)
	out := imapFetchFields{size: -1}
	msg := cmd.Next()
	if msg == nil {
		_ = cmd.Close()
		return out, errIMAPFetch
	}
	var received uint32
	var invalid, tooLong bool
	for item := msg.Next(); item != nil; item = msg.Next() {
		switch v := item.(type) {
		case imapclient.FetchItemDataUID:
			invalid = invalid || received != 0
			received = uint32(v.UID)
		case imapclient.FetchItemDataRFC822Size:
			invalid = invalid || out.size >= 0 || v.Size < 0
			out.size = v.Size
		case imapclient.FetchItemDataBodySection:
			if v.Literal == nil || v.Section == nil || out.raw != nil || limit == 0 || !v.MatchCommand(opts.BodySection[0]) {
				invalid = true
				continue
			}
			b, err := io.ReadAll(io.LimitReader(v.Literal, int64(limit)+1))
			out.raw = b
			invalid = invalid || err != nil
			tooLong = len(b) > limit
		case imapclient.FetchItemDataBodyStructure:
			invalid = invalid || out.structure != nil || !v.IsExtended
			out.structure = v.BodyStructure
		}
	}
	extra := cmd.Next() != nil
	if err := cmd.Close(); err != nil || received != uid || extra || invalid {
		return imapFetchFields{}, errIMAPFetch
	}
	if tooLong {
		return imapFetchFields{}, errIMAPMessageRejected
	}
	return out, nil
}

func imapAttachmentCount(structure imap.BodyStructure) (int, error) {
	var count, parts int
	var tooComplex bool
	structure.Walk(func(path []int, part imap.BodyStructure) bool {
		parts++
		if parts > maxEmailParts || len(path) > maxEmailDepth+1 {
			tooComplex = true
			return false
		}
		disposition := part.Disposition()
		attached := disposition != nil && (strings.EqualFold(disposition.Value, "attachment") || disposition.Params["filename"] != "")
		switch p := part.(type) {
		case *imap.BodyStructureSinglePart:
			attached = attached || p.Filename() != ""
		case *imap.BodyStructureMultiPart:
			attached = attached || (p.Extended != nil && p.Extended.Params["name"] != "")
		}
		if attached {
			count++
		}
		return !attached
	})
	if tooComplex {
		return 0, errIMAPMessageRejected
	}
	return min(count, inbound.MaxAttachments), nil
}
