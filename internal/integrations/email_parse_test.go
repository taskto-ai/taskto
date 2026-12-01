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
	const header = "From: a@example.test\r\n\r\n"
	atLimit := header + strings.Repeat("x", maxEmailBytes-len(header))
	if _, err := parseEmail(strings.NewReader(atLimit), 1, 1, now); err != nil {
		t.Fatalf("valid message at size limit: %v", err)
	}
	if _, err := parseEmail(strings.NewReader(atLimit+"x"), 1, 1, now); err == nil {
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

func TestEmailMessageIDIgnoresComments(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	root, err := parseEmail(strings.NewReader("Message-ID: (ignore <fake@test>) <root@test> (mailer)\r\n\r\nRoot"), 1, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := parseEmail(strings.NewReader("Message-ID: <reply@test>\r\nReferences: (comment) <root@test>\r\n\r\nReply"), 1, 2, now)
	if err != nil {
		t.Fatal(err)
	}
	if root.ProviderID != "<root@test>" || root.ThreadKey != root.ProviderID || reply.ThreadKey != root.ThreadKey {
		t.Fatalf("root ID %q, root thread %q, reply thread %q", root.ProviderID, root.ThreadKey, reply.ThreadKey)
	}
}

func TestEmailRelatedSelectsRoot(t *testing.T) {
	const parts = "--rel\r\nContent-Type: text/html\r\nContent-ID: <resource@test>\r\n\r\n<p>Resource</p>\r\n" +
		"--rel\r\nContent-Type: text/html\r\nContent-ID: <root@test>\r\n\r\n<p>Message</p>\r\n" +
		"--rel\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=note.txt\r\n\r\nHidden\r\n--rel--\r\n"
	for _, tc := range []struct{ start, want string }{
		{"", "Resource"},
		{"; start=\"<root@test>\"", "Message"},
	} {
		raw := "Content-Type: multipart/related; boundary=rel" + tc.start + "\r\n\r\n" + parts
		msg, err := parseEmail(strings.NewReader(raw), 1, 1, time.Now())
		if err != nil || msg.Body != tc.want || msg.Attachments != 1 {
			t.Fatalf("start %q: body %q, attachments %d, error %v", tc.start, msg.Body, msg.Attachments, err)
		}
	}
}

func TestEmailBase64IgnoresMIMEWhitespace(t *testing.T) {
	const headers = "Content-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\n"
	msg, err := parseEmail(strings.NewReader(headers+"SGVs \tbG8=\r\n"), 1, 1, time.Now())
	if err != nil || msg.Body != "Hello" {
		t.Fatalf("body %q, error %v", msg.Body, err)
	}
	if _, err := parseEmail(strings.NewReader(headers+"SGVs bG8"), 1, 1, time.Now()); err == nil {
		t.Fatal("accepted base64 without padding")
	}
}
