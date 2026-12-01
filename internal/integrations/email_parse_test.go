package integrations

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/inbound"
)

func TestEmailMIMEAndIdentity(t *testing.T) {
	raw := "From: =?ISO-8859-1?Q?Andr=E9?= <a@example.test>\r\nSubject: =?ISO-8859-1?Q?Caf=E9?=\r\nMessage-ID: <message@test>\r\nReferences: <first@test> <second@test>\r\nDate: Tue, 01 Dec 2026 12:00:00 +0000\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=mix\r\n\r\n--mix\r\nContent-Type: multipart/alternative; boundary=alt\r\n\r\n--alt\r\nContent-Type: text/html\r\n\r\n<p>HTML</p><script>secret</script>\r\n--alt\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nCaf=E9\r\n--alt--\r\n--mix\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=x\r\n\r\nattachment-secret\r\n--mix--\r\n"
	m, err := parseEmail(strings.NewReader(raw), 1, 2, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if m.ProviderID != "<message@test>" || m.ThreadKey != "<first@test>" || m.FromName != "André" || m.FromAddress != "a@example.test" || m.Subject != "Café" || m.Body != "Café" || m.Attachments != 1 {
		t.Fatalf("unexpected message: %+v", m)
	}
}

func TestEmailFallbacksAndHTML(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := "In-Reply-To: <parent@test>\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Hello <b>world</b></p><style>hidden</style><script>secret</script>"
	m, err := parseEmail(strings.NewReader(raw), 7, 9, now)
	if err != nil {
		t.Fatal(err)
	}
	if m.ProviderID != "7:9" || m.ThreadKey != "<parent@test>" || m.FromAddress != "unknown" || !m.OccurredAt.Equal(now) || m.Body != "Hello  world" {
		t.Fatalf("unexpected message: %+v", m)
	}
}

func TestEmailBounds(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := "From: a@example.test\r\n\r\n" + strings.Repeat("é", inbound.MaxBody)
	m, err := parseEmail(strings.NewReader(raw), 1, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Body) != inbound.MaxBody || !utf8.ValidString(m.Body) {
		t.Fatalf("body length %d", len(m.Body))
	}
	if _, err := parseEmail(strings.NewReader(strings.Repeat("x", maxEmailBytes+1)), 1, 1, now); err == nil {
		t.Fatal("oversized message accepted")
	}
	var parts strings.Builder
	parts.WriteString("Content-Type: multipart/mixed; boundary=x\r\n\r\n")
	for i := 0; i < inbound.MaxAttachments+1; i++ {
		fmt.Fprint(&parts, "--x\r\nContent-Disposition: attachment; filename=x\r\n\r\nsecret\r\n")
	}
	parts.WriteString("--x--\r\n")
	m, err = parseEmail(strings.NewReader(parts.String()), 1, 1, now)
	if err != nil || m.Attachments != inbound.MaxAttachments || strings.Contains(m.Body, "secret") {
		t.Fatalf("attachments: %+v, %v", m, err)
	}
}
