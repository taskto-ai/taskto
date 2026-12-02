package mail

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/integrations/testprovider"
)

func reply() Message {
	return Message{To: []string{"ana@example.com"}, Subject: "Re: Hi", Text: "Hello", MessageID: "<mine.1@example.com>",
		InReplyTo: "<orig.1@customer.example>", References: []string{"<first.1@customer.example>", "<orig.1@customer.example>"}}
}

func TestThreadingHeadersAreWritten(t *testing.T) {
	s := testprovider.NewSMTP(t, false)
	data, err := senderFor(s, SMTPConfig{}).Deliver(ctx(t), reply())
	if err != nil {
		t.Fatal(err)
	}
	got := sentTo(t, s).Data
	for _, want := range []string{"Message-ID: <mine.1@example.com>\r\n", "In-Reply-To: <orig.1@customer.example>\r\n",
		"References: <first.1@customer.example>\r\n <orig.1@customer.example>\r\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the message lacks %q:\n%s", want, got)
		}
	}
	if strings.TrimSpace(string(data)) != strings.TrimSpace(got) {
		t.Errorf("Deliver returned bytes that aren't what the server received")
	}
}

func TestAMessageWithoutThreadingGetsAGeneratedID(t *testing.T) {
	s := testprovider.NewSMTP(t, false)
	if err := senderFor(s, SMTPConfig{}).Send(ctx(t), hello); err != nil {
		t.Fatal(err)
	}
	got := sentTo(t, s).Data
	if strings.Contains(got, "In-Reply-To") || strings.Contains(got, "References") || !strings.Contains(got, "Message-ID: <") {
		t.Errorf("unexpected headers:\n%s", got)
	}
}

func TestThreadingValuesAreCheckedBeforeConnecting(t *testing.T) {
	many := make([]string, maxReferences+1)
	for i := range many {
		many[i] = fmt.Sprintf("<r%d@customer.example>", i)
	}
	cases := map[string]func(*Message){
		"a line break in the reply id":    func(m *Message) { m.InReplyTo = "<a@b.example>\r\nBcc: x@y.example" },
		"a line break in a reference":     func(m *Message) { m.References = []string{"<a@b.example>\nBcc: x@y.example"} },
		"a line break in the message id":  func(m *Message) { m.MessageID = "<a@b.example>\r\nX: y" },
		"a reference with no brackets":    func(m *Message) { m.References = []string{"a@b.example"} },
		"an empty reference":              func(m *Message) { m.References = []string{""} },
		"a space inside an id":            func(m *Message) { m.InReplyTo = "<a b@c.example>" },
		"an id with no host":              func(m *Message) { m.InReplyTo = "<abc>" },
		"too many references":             func(m *Message) { m.References = many },
		"an id that is far too long":      func(m *Message) { m.InReplyTo = "<" + strings.Repeat("a", 300) + "@b.example>" },
		"a header injection in a subject": func(m *Message) { m.Subject = "x\r\nBcc: a@b.example" },
	}
	s := testprovider.NewSMTP(t, false)
	m := senderFor(s, SMTPConfig{})
	for name, mutate := range cases {
		msg := reply()
		mutate(&msg)
		if _, err := m.Deliver(ctx(t), msg); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if len(s.Commands()) != 0 {
		t.Errorf("a refused message reached the server: %v", s.Commands())
	}
}

func TestAnErrorOnceTheMessageStartedIsFlaggedAfterData(t *testing.T) {
	for name, tc := range map[string]struct {
		setup     func(*testprovider.SMTP)
		afterData bool
	}{
		"connection lost after the text": {func(s *testprovider.SMTP) { s.DropAfterData = true }, true},
		"a refusal of the text":          {func(s *testprovider.SMTP) { s.RejectData = "451 4.3.0 try later" }, true},
		"a refused DATA command":         {func(s *testprovider.SMTP) { s.RejectCommand = "554 5.5.1 no" }, false},
		"a refused recipient":            {func(s *testprovider.SMTP) { s.RejectRcpt = "550 5.1.1 no such user" }, false},
		"a refused sign-in":              {func(s *testprovider.SMTP) { s.User, s.Pass = "u", "other" }, false},
	} {
		s := testprovider.NewSMTP(t, false)
		tc.setup(s)
		cfg := SMTPConfig{}
		if s.User != "" {
			cfg = SMTPConfig{Username: "u", Password: "wrong"}
		}
		err := senderFor(s, cfg).Send(ctx(t), reply())
		var se *SendError
		if !errors.As(err, &se) || se.AfterData != tc.afterData {
			t.Errorf("%s: %v (AfterData %v, want %v)", name, err, se != nil && se.AfterData, tc.afterData)
		}
	}
}

func TestCheckSignsInAndQuitsWithoutSending(t *testing.T) {
	s := testprovider.NewSMTP(t, false)
	s.User, s.Pass = "u", "p"
	if err := senderFor(s, SMTPConfig{Username: "u", Password: "p"}).Check(ctx(t)); err != nil {
		t.Fatal(err)
	}
	cmds := strings.Join(s.Commands(), " ")
	if !strings.Contains(cmds, "AUTH") || !strings.Contains(cmds, "QUIT") || strings.Contains(cmds, "MAIL") || len(s.Messages()) != 0 {
		t.Errorf("commands %s", cmds)
	}
	var se *SendError
	if err := senderFor(s, SMTPConfig{Username: "u", Password: "no"}).Check(ctx(t)); !errors.As(err, &se) || se.Stage != StageAuth {
		t.Errorf("a refused sign-in: %v", err)
	}
}

func TestAPayloadWriteThatFailsOnceTheTextStartedIsFlaggedAfterData(t *testing.T) {
	s := testprovider.NewSMTP(t, false)
	s.StallAfterDataCommand = true
	msg := reply()
	msg.Text = strings.Repeat("a long line of text\r\n", 2<<20)
	err := senderFor(s, SMTPConfig{Timeout: 500 * time.Millisecond}).Send(ctx(t), msg)
	var se *SendError
	if !errors.As(err, &se) || !se.AfterData || se.Stage != StageSend {
		t.Fatalf("%v (AfterData %v)", err, se != nil && se.AfterData)
	}
}

func TestALongSubjectIsFoldedSoNoLinePassesTheLimit(t *testing.T) {
	for name, subject := range map[string]string{
		"non-ASCII":         strings.Repeat("á", 1500),
		"ASCII with spaces": strings.Repeat("word ", 400),
	} {
		s := testprovider.NewSMTP(t, false)
		msg := reply()
		msg.Subject = subject
		data, err := senderFor(s, SMTPConfig{}).Deliver(ctx(t), msg)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(data), "\r\n") {
			if len(line) > 998 {
				t.Errorf("%s: a line of %d bytes", name, len(line))
			}
		}
	}
}

func TestARecipientWithControlFormatOrSeparatorCharactersIsRefusedBeforeConnecting(t *testing.T) {
	s := testprovider.NewSMTP(t, false)
	for _, r := range []rune{0x85, 0x9f, 0x200b, 0x202e, 0x2028, 0x2029} {
		msg := reply()
		msg.To = []string{"ana" + string(r) + "x@example.com"}
		if _, err := senderFor(s, SMTPConfig{}).Deliver(ctx(t), msg); err == nil {
			t.Errorf("U+%04X was accepted", r)
		}
	}
	if len(s.Commands()) != 0 {
		t.Errorf("a refused message reached the server: %v", s.Commands())
	}
}
