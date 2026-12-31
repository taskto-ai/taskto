package integrations

import (
	"context"
	"encoding/base64"
	"errors"
	"html"
	"mime"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	gmailHost          = "gmail.googleapis.com"
	mailPageSize       = 10
	maxMailQuery       = 500
	maxMailPage        = 512
	maxMailLine        = 300
	maxMailRecipients  = 1000
	maxMailText        = 200 << 10
	maxMailBytes       = 8 << 20
	maxMailParts       = 500
	maxMailDepth       = 20
	maxMailAttachments = 50
)

var mailID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type MailQuery struct {
	AccountRequest
	Text string
	Page string
}

type MailHeader struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Cc      string `json:"cc,omitempty"`
	Subject string `json:"subject"`
}

type MailSummary struct {
	ID         string
	ReceivedAt string
	Unread     bool
	Header     MailHeader
	Snippet    string
}

type MailPage struct {
	Integration int64
	Messages    []MailSummary
	Next        string
}

type MailAttachment struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

type MailMessage struct {
	Integration     int64
	ReceivedAt      string
	Unread          bool
	Header          MailHeader
	Text            string
	Incomplete      bool
	Attachments     []MailAttachment
	MoreAttachments bool
}

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Filename string `json:"filename"`
	Headers  []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
	Body struct {
		AttachmentID string `json:"attachmentId"`
		Size         int64  `json:"size"`
		Data         string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	ID       string    `json:"id"`
	Received string    `json:"internalDate"`
	Labels   []string  `json:"labelIds"`
	Snippet  string    `json:"snippet"`
	Payload  gmailPart `json:"payload"`
}

func (s *Service) SearchMail(ctx context.Context, q MailQuery) (MailPage, error) {
	if !utf8.ValidString(q.Text) || strings.TrimSpace(q.Text) == "" || utf8.RuneCountInString(q.Text) > maxMailQuery ||
		len(q.Page) > maxMailPage || !printable(q.Page) {
		return MailPage{}, ErrAccountInput
	}
	a, err := s.openAccount(ctx, gmail, q.AccountRequest)
	if err != nil {
		return MailPage{}, err
	}
	values := url.Values{"q": {q.Text}, "maxResults": {strconv.Itoa(mailPageSize)}, "fields": {"messages(id),nextPageToken"}}
	if q.Page != "" {
		values.Set("pageToken", q.Page)
	}
	var found struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
		Next string `json:"nextPageToken"`
	}
	if err := a.get(ctx, gmail, gmailHost, "/gmail/v1/users/me/messages", values, 64<<10, &found); err != nil {
		return MailPage{}, err
	}
	if len(found.Messages) > mailPageSize || len(found.Next) > maxMailPage || !printable(found.Next) {
		return MailPage{}, ErrAccountRefused
	}
	page := MailPage{Integration: a.req.Integration, Messages: []MailSummary{}, Next: found.Next}
	for _, m := range found.Messages {
		message, err := a.message(ctx, m.ID, url.Values{
			"format": {"metadata"}, "metadataHeaders": {"From", "To", "Subject"},
			"fields": {"id,internalDate,labelIds,snippet,payload/headers"},
		}, 256<<10)
		if errors.Is(err, ErrAccountItemMissing) {
			continue
		}
		if err != nil {
			return MailPage{}, err
		}
		received, unread := message.standing()
		page.Messages = append(page.Messages, MailSummary{
			ID: message.ID, ReceivedAt: received, Unread: unread, Header: message.header(),
			Snippet: untrustedLine(html.UnescapeString(message.Snippet), maxMailLine),
		})
	}
	if err := a.allowed(ctx, gmail); err != nil {
		return MailPage{}, err
	}
	return page, nil
}

func (s *Service) ReadMail(ctx context.Context, req AccountRequest, id string) (MailMessage, error) {
	if !mailID.MatchString(id) || req.Integration < 1 {
		return MailMessage{}, ErrAccountInput
	}
	a, err := s.openAccount(ctx, gmail, req)
	if err != nil {
		return MailMessage{}, err
	}
	message, err := a.message(ctx, id, url.Values{"format": {"full"}, "fields": {"id,internalDate,labelIds,payload"}}, maxMailBytes)
	if err != nil {
		return MailMessage{}, err
	}
	received, unread := message.standing()
	body := mailBody{attachments: []MailAttachment{}}
	text := body.text(message.Payload, 0)
	text, long := shortened(strings.TrimSpace(untrustedText(text)), maxMailText)
	if err := a.allowed(ctx, gmail); err != nil {
		return MailMessage{}, err
	}
	return MailMessage{
		Integration: a.req.Integration, ReceivedAt: received, Unread: unread, Header: message.header(),
		Text: text, Incomplete: long || body.incomplete, Attachments: body.attachments, MoreAttachments: body.more,
	}, nil
}

func (a *accountCall) message(ctx context.Context, id string, values url.Values, limit int64) (gmailMessage, error) {
	var m gmailMessage
	if !mailID.MatchString(id) {
		return m, ErrAccountRefused
	}
	if err := a.get(ctx, gmail, gmailHost, "/gmail/v1/users/me/messages/"+id, values, limit, &m); err != nil {
		return m, err
	}
	if m.ID != id {
		return m, ErrAccountRefused
	}
	return m, nil
}

func (m gmailMessage) standing() (received string, unread bool) {
	if ms, err := strconv.ParseInt(m.Received, 10, 64); err == nil && ms > 0 {
		received = time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	for _, label := range m.Labels {
		unread = unread || label == "UNREAD"
	}
	return received, unread
}

func (m gmailMessage) header() MailHeader {
	var h MailHeader
	for _, field := range m.Payload.Headers {
		switch strings.ToLower(field.Name) {
		case "from":
			h.From = headerLine(field.Value, maxMailLine)
		case "to":
			h.To = headerLine(field.Value, maxMailRecipients)
		case "cc":
			h.Cc = headerLine(field.Value, maxMailRecipients)
		case "subject":
			h.Subject = headerLine(field.Value, maxMailLine)
		}
	}
	return h
}

func headerLine(value string, limit int) string {
	if decoded, err := (&mime.WordDecoder{}).DecodeHeader(value); err == nil {
		value = decoded
	}
	return untrustedLine(value, limit)
}

type mailBody struct {
	parts       int
	incomplete  bool
	more        bool
	attachments []MailAttachment
}

func (b *mailBody) text(p gmailPart, depth int) string {
	b.parts++
	if b.parts > maxMailParts || depth > maxMailDepth {
		b.incomplete = true
		return ""
	}
	kind := strings.ToLower(p.MimeType)
	switch {
	case p.Filename != "" || kind == "message/rfc822":
		b.attach(p)
		return ""
	case strings.HasPrefix(kind, "multipart/"):
		return b.multipart(p, kind == "multipart/alternative", depth)
	case kind != "text/plain" && kind != "text/html":
		if p.Body.Size > 0 {
			b.attach(p)
		}
		return ""
	case p.Body.AttachmentID != "":
		b.incomplete = true
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p.Body.Data, "="))
	if err != nil {
		b.incomplete = true
		return ""
	}
	if kind == "text/plain" {
		return string(data)
	}
	text, ok := htmlText(data)
	b.incomplete = b.incomplete || !ok
	return text
}

func (b *mailBody) multipart(p gmailPart, alternative bool, depth int) string {
	var plain, rest []string
	for _, part := range p.Parts {
		text := b.text(part, depth+1)
		if strings.TrimSpace(text) == "" {
			continue
		}
		if alternative && strings.EqualFold(part.MimeType, "text/plain") {
			plain = append(plain, text)
			continue
		}
		rest = append(rest, text)
	}
	if len(plain) > 0 {
		return strings.Join(plain, "\n")
	}
	if alternative && len(rest) > 1 {
		rest = rest[len(rest)-1:]
	}
	return strings.Join(rest, "\n")
}

func (b *mailBody) attach(p gmailPart) {
	if len(b.attachments) == maxMailAttachments {
		b.more = true
		return
	}
	b.attachments = append(b.attachments, MailAttachment{
		Name: untrustedLine(p.Filename, maxMailLine), Type: untrustedLine(p.MimeType, 100), Size: max(p.Body.Size, 0),
	})
}
