package integrations

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/htmlindex"

	"taskto.ai/taskto/internal/inbound"
)

const maxEmailBytes = 1 << 20
const maxEmailParts = 256
const maxEmailDepth = 16

type emailBodies struct {
	hasPlain    bool
	plain       string
	html        string
	attachments int
	parts       int
}

func parseEmail(r io.Reader, uidValidity, uid uint32, now time.Time) (inbound.Message, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxEmailBytes+1))
	if err != nil {
		return inbound.Message{}, err
	}
	if len(raw) > maxEmailBytes {
		return inbound.Message{}, fmt.Errorf("email exceeds size limit")
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return inbound.Message{}, err
	}
	bodies := &emailBodies{}
	if err := bodies.read(textproto.MIMEHeader(msg.Header), msg.Body, 0, true); err != nil {
		return inbound.Message{}, err
	}
	body := bodies.plain
	if !bodies.hasPlain {
		body = bodies.html
	}
	out := emailEnvelope(msg.Header, uidValidity, uid, now)
	out.Body = emailText(body, inbound.MaxBody, true)
	out.Attachments = bodies.attachments
	if err := out.Check(); err != nil {
		return inbound.Message{}, err
	}
	return out, nil
}

func emailEnvelope(header mail.Header, uidValidity, uid uint32, now time.Time) inbound.Message {
	decoder := &mime.WordDecoder{CharsetReader: emailCharsetReader}
	fallback := fmt.Sprintf("%d:%d", uidValidity, uid)
	id := emailID(firstMessageID(header.Get("Message-ID")), fallback, inbound.MaxProviderID)
	thread := firstMessageID(header.Get("References"))
	if thread == "" {
		thread = firstMessageID(header.Get("In-Reply-To"))
	}
	if thread == "" {
		thread = id
	}
	thread = emailID(thread, id, inbound.MaxThreadKey)
	address, name := "unknown", ""
	parser := mail.AddressParser{WordDecoder: decoder}
	if from, e := parser.ParseList(header.Get("From")); e == nil && len(from) > 0 {
		address = emailText(from[0].Address, inbound.MaxFromAddress, false)
		if address != from[0].Address {
			address = ""
		}
		name = emailText(from[0].Name, inbound.MaxFromName, false)
		if address == "" {
			address = "unknown"
		}
	}
	subject := header.Get("Subject")
	if decoded, e := decoder.DecodeHeader(subject); e == nil {
		subject = decoded
	}
	occurred := now
	if date, e := mail.ParseDate(header.Get("Date")); e == nil && date.Year() >= 2000 {
		occurred = date
	}
	return inbound.Message{ProviderID: id, Channel: inbound.ChannelEmail, ThreadKey: thread, FromAddress: address, FromName: name, Subject: emailText(subject, inbound.MaxSubject, false), OccurredAt: occurred}
}

func emailCharsetReader(label string, input io.Reader) (io.Reader, error) {
	enc, err := htmlindex.Get(label)
	if err != nil {
		return nil, err
	}
	return enc.NewDecoder().Reader(input), nil
}

func (b *emailBodies) read(h textproto.MIMEHeader, r io.Reader, depth int, body bool) error {
	b.parts++
	if b.parts > maxEmailParts || depth > maxEmailDepth {
		return fmt.Errorf("email MIME structure exceeds limit")
	}
	media, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil && h.Get("Content-Type") != "" {
		return err
	}
	if media == "" {
		media = "text/plain"
	}
	disposition, dispParams, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	if disposition == "attachment" || dispParams["filename"] != "" || params["name"] != "" {
		if b.attachments < inbound.MaxAttachments {
			b.attachments++
		}
		return nil
	}
	if strings.HasPrefix(media, "multipart/") {
		if params["boundary"] == "" {
			return fmt.Errorf("missing MIME boundary")
		}
		mr := multipart.NewReader(r, params["boundary"])
		root := firstMessageID(params["start"])
		for i := 0; ; i++ {
			part, e := mr.NextRawPart()
			if errors.Is(e, io.EOF) {
				return nil
			}
			if e != nil {
				return e
			}
			partBody := body
			if media == "multipart/related" {
				if params["start"] != "" {
					partBody = body && root != "" && firstMessageID(part.Header.Get("Content-ID")) == root
				} else {
					partBody = body && i == 0
				}
			}
			e = b.read(part.Header, part, depth+1, partBody)
			if e != nil {
				return e
			}
		}
	}
	if !body || (media != "text/plain" && media != "text/html") {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		encoded, err := io.ReadAll(io.LimitReader(r, maxEmailBytes+1))
		if err != nil {
			return err
		}
		if len(encoded) > maxEmailBytes {
			return fmt.Errorf("encoded email exceeds size limit")
		}
		encoded = bytes.ReplaceAll(encoded, []byte(" "), nil)
		encoded = bytes.ReplaceAll(encoded, []byte("\t"), nil)
		r = base64.NewDecoder(base64.StdEncoding, bytes.NewReader(encoded))
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	case "", "7bit", "8bit", "binary":
	default:
		return fmt.Errorf("unsupported MIME transfer encoding")
	}
	if charset := params["charset"]; charset != "" {
		r, err = emailCharsetReader(charset, r)
		if err != nil {
			return err
		}
	}
	data, err := io.ReadAll(io.LimitReader(r, maxEmailBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxEmailBytes {
		return fmt.Errorf("decoded email exceeds size limit")
	}
	if media == "text/plain" && !b.hasPlain {
		b.hasPlain = true
		b.plain = string(data)
	}
	if media == "text/html" && b.html == "" {
		b.html, err = emailHTML(data)
	}
	return err
}

func emailHTML(data []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style") {
			return
		}
		if n.Type == html.TextNode {
			out.WriteString(n.Data)
			out.WriteByte(' ')
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	return strings.TrimSpace(out.String()), nil
}

func firstMessageID(s string) string {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '\\':
			if depth > 0 {
				i++
			}
		case '<':
			if depth == 0 {
				end := strings.IndexByte(s[i:], '>')
				if end > 1 {
					return s[i : i+end+1]
				}
				return ""
			}
		}
	}
	return ""
}

func emailID(s, fallback string, max int) string {
	s = emailText(strings.TrimSpace(s), maxEmailBytes, false)
	if s == "" {
		return fallback
	}
	if len(s) > max {
		return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(s)))
	}
	return s
}

func emailText(s string, max int, multiline bool) string {
	var out strings.Builder
	for _, r := range s {
		if r == utf8.RuneError {
			continue
		}
		if r < ' ' || r == 0x7f {
			if multiline && (r == '\n' || r == '\r' || r == '\t') {
			} else {
				continue
			}
		}
		if out.Len()+utf8.RuneLen(r) > max {
			break
		}
		out.WriteRune(r)
	}
	return out.String()
}
