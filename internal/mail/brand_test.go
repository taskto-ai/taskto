package mail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	netmail "net/mail"
	"strings"
	"testing"
	"time"
)

func TestMailsCarryTheServersNameAndItCannotAddAHeader(t *testing.T) {
	name, failure := "", error(nil)
	var sent Message
	svc := NewService(senderFunc(func(m Message) error { sent = m; return nil }), Info{}).
		WithBrand(func(context.Context) (string, error) { return name, failure })
	params := map[string]string{"inviter": "Ana", "workspace": "taskto.ai fans", "days": "7", "action_url": "https://example.com/invite"}
	send := func() *netmail.Message {
		t.Helper()
		if err := svc.SendTemplate(ctx(t), "bob@example.com", "en", "invite", params); err != nil {
			t.Fatal(err)
		}
		env, err := build(&netmail.Address{Address: "taskto@example.com"}, sent, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		got, err := netmail.ReadMessage(bytes.NewReader(env.data))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(got.Body); err != nil {
			t.Fatal(err)
		}
		if len(got.Header) != 9 || got.Header.Get("Bcc") != "" {
			t.Fatalf("%q changed the headers: %v", name, got.Header)
		}
		return got
	}
	for given, want := range map[string]string{
		"Oak & Pine":                  "Oak & Pine",
		"Oak\r\nBcc: eve@example.com": "Oak Bcc: eve@example.com",
		"Oak\u2028Pine\nX: y":         "Oak Pine X: y",
		`"<b>Oak</b>"`:                `"<b>Oak</b>"`,
		"{workspace} {nothing}":       "{workspace} {nothing}",
		"\u200fשלום":                  "\u200fשלום",
		"A":                           "A",
		"=?UTF-8?Q?Pine?=":            "=?UTF-8?Q?Pine?=",
		"Oak=?utf-8?b?UGluZQ==?= & a long enough name to fold": "Oak=?utf-8?b?UGluZQ==?= & a long enough name to fold",
		strings.Repeat("ä", 64):                                strings.Repeat("ä", 64),
		strings.Repeat("Oak-Pine", 8):                          strings.Repeat("Oak-Pine", 8),
	} {
		name = given
		subject, err := new(mime.WordDecoder).DecodeHeader(send().Header.Get("Subject"))
		if err != nil || subject != "Ana invited you to taskto.ai fans on "+want {
			t.Errorf("%q: subject %q %v", given, subject, err)
		}
		if strings.Contains(sent.HTML, "<b>") || !strings.Contains(sent.Text, "Sent by "+want+", the server") {
			t.Errorf("%q: %s", given, sent.Text)
		}
	}
	name, failure = "Oak", errors.New("busy")
	send()
	if !strings.HasSuffix(sent.Subject, "on taskto.ai") {
		t.Errorf("an unread name: %q", sent.Subject)
	}
	name, failure = "taskto.ai", nil
	send()
	if !strings.HasSuffix(sent.Subject, "on taskto.ai") {
		t.Errorf("after a reset: %q", sent.Subject)
	}
}
