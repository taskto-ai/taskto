package mail

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"net/textproto"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	maxRecipients = 50
	maxReferences = 20
)

var messageIDPattern = regexp.MustCompile(`^<[A-Za-z0-9!#$%&'*+/=?^_{|}~.-]{1,200}@[A-Za-z0-9.-]{1,253}>$`)

var messageIDDomain = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)

type envelope struct {
	from string
	to   []string
	data []byte
}

func envelopeAddress(a *netmail.Address) string {
	bare := (&netmail.Address{Address: a.Address}).String()
	return strings.TrimSuffix(strings.TrimPrefix(bare, "<"), ">")
}

func build(from *netmail.Address, m Message, now time.Time) (*envelope, error) {
	if len(m.To) == 0 {
		return nil, errors.New("mail: a message needs a recipient")
	}
	if len(m.To) > maxRecipients {
		return nil, fmt.Errorf("mail: a message has at most %d recipients", maxRecipients)
	}
	if strings.TrimSpace(m.Text) == "" {
		return nil, errors.New("mail: a message needs a text body")
	}
	if strings.ContainsAny(m.Subject, "\r\n") {
		return nil, errors.New("mail: the subject is one line")
	}
	if err := checkThreading(m); err != nil {
		return nil, err
	}
	env := &envelope{from: envelopeAddress(from)}
	var to []string
	for _, raw := range m.To {
		a, err := netmail.ParseAddress(raw)
		if err != nil || !PlainAddress(a.Address) {
			return nil, errors.New("mail: a recipient isn't an email address")
		}
		env.to = append(env.to, envelopeAddress(a))
		to = append(to, a.String())
	}

	var buf bytes.Buffer
	header := func(name, value string) { buf.WriteString(name + ": " + value + "\r\n") }
	header("From", from.String())
	header("To", strings.Join(to, ",\r\n "))
	header("Subject", foldHeader(len("Subject: "), encodedSubject(strings.TrimSpace(m.Subject))))
	header("Date", now.Format(time.RFC1123Z))
	id := m.MessageID
	if id == "" {
		var err error
		if id, err = messageID(from.Address); err != nil {
			return nil, err
		}
	}
	header("Message-ID", id)
	if m.InReplyTo != "" {
		header("In-Reply-To", m.InReplyTo)
	}
	if len(m.References) > 0 {
		header("References", strings.Join(m.References, "\r\n "))
	}
	header("MIME-Version", "1.0")
	header("Auto-Submitted", "auto-generated")
	header("X-Auto-Response-Suppress", "All")

	if m.HTML == "" {
		header("Content-Type", `text/plain; charset="utf-8"`)
		header("Content-Transfer-Encoding", "quoted-printable")
		buf.WriteString("\r\n")
		if err := writeQP(&buf, m.Text); err != nil {
			return nil, err
		}
		env.data = endWithLineBreak(buf.Bytes())
		return env, nil
	}

	mw := multipart.NewWriter(&buf)
	header("Content-Type", `multipart/alternative; boundary="`+mw.Boundary()+`"`)
	buf.WriteString("\r\n")
	for _, part := range []struct{ typ, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		w, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.typ + `; charset="utf-8"`},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		if err := writeQP(w, part.body); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	env.data = endWithLineBreak(buf.Bytes())
	return env, nil
}

func encodedSubject(subject string) string {
	encoded := mime.QEncoding.Encode("utf-8", subject)
	if encoded != subject || !strings.Contains(subject, "=?") {
		return encoded
	}
	var words []string
	for chunk := range slices.Chunk([]byte(subject), 16) {
		word := "=?utf-8?q?"
		for _, b := range chunk {
			word += fmt.Sprintf("=%02X", b)
		}
		words = append(words, word+"?=")
	}
	return strings.Join(words, " ")
}

func endWithLineBreak(data []byte) []byte {
	if bytes.HasSuffix(data, []byte("\r\n")) {
		return data
	}
	return append(data, '\r', '\n')
}

func foldHeader(used int, value string) string {
	var b strings.Builder
	for i, word := range strings.Split(value, " ") {
		switch {
		case i == 0:
		case used+1+len(word) > 76:
			b.WriteString("\r\n ")
			used = 1
		default:
			b.WriteByte(' ')
			used++
		}
		b.WriteString(word)
		used += len(word)
	}
	return b.String()
}

func PlainAddress(address string) bool {
	for _, r := range address {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

func writeQP(w interface{ Write([]byte) (int, error) }, text string) error {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.ReplaceAll(text, "\n", "\r\n")
	qp := quotedprintable.NewWriter(w)
	if _, err := qp.Write([]byte(text)); err != nil {
		return err
	}
	return qp.Close()
}

func messageID(from string) (string, error) {
	domain := "localhost"
	if i := strings.LastIndex(from, "@"); i >= 0 && i < len(from)-1 && messageIDDomain.MatchString(from[i+1:]) {
		domain = from[i+1:]
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "<" + hex.EncodeToString(b[:]) + "@" + domain + ">", nil
}

func checkThreading(m Message) error {
	if len(m.References) > maxReferences {
		return fmt.Errorf("mail: a message has at most %d references", maxReferences)
	}
	ids := append([]string{m.MessageID, m.InReplyTo}, m.References...)
	for i, id := range ids {
		if id == "" && i < 2 {
			continue
		}
		if !messageIDPattern.MatchString(id) {
			return errors.New("mail: a message id is <local@host>")
		}
	}
	return nil
}

func ValidMessageID(id string) bool { return messageIDPattern.MatchString(id) }

func NewMessageID(from string) (string, error) { return messageID(from) }
