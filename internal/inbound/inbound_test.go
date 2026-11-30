package inbound

import (
	"strings"
	"testing"
	"time"
)

func valid() Message {
	return Message{
		ProviderID: "m-1", Channel: ChannelEmail, ThreadKey: "t-1", FromAddress: "customer@example.test", FromName: "A Customer",
		Subject: "Hello", Body: "Line one\nLine two\ttabbed", Attachments: 2, OccurredAt: time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC),
	}
}

func TestACompleteMessagePassesCheck(t *testing.T) {
	if err := valid().Check(); err != nil {
		t.Fatal(err)
	}
	for _, channel := range Channels {
		m := valid()
		m.Channel = channel
		if err := m.Check(); err != nil {
			t.Errorf("%s: %v", channel, err)
		}
	}
	atLimits := valid()
	atLimits.ProviderID = strings.Repeat("a", MaxProviderID)
	atLimits.ThreadKey = strings.Repeat("a", MaxThreadKey)
	atLimits.FromAddress = strings.Repeat("a", MaxFromAddress)
	atLimits.FromName = strings.Repeat("a", MaxFromName)
	atLimits.Subject = strings.Repeat("a", MaxSubject)
	atLimits.Body = strings.Repeat("a", MaxBody)
	atLimits.Attachments = MaxAttachments
	if err := atLimits.Check(); err != nil {
		t.Fatalf("a message at every limit: %v", err)
	}
}

func TestCheckRefusesWhatIsOutOfBounds(t *testing.T) {
	cases := map[string]func(*Message){
		"unknown channel":        func(m *Message) { m.Channel = "sms" },
		"empty channel":          func(m *Message) { m.Channel = "" },
		"no provider id":         func(m *Message) { m.ProviderID = "" },
		"long provider id":       func(m *Message) { m.ProviderID = strings.Repeat("a", MaxProviderID+1) },
		"newline in provider id": func(m *Message) { m.ProviderID = "a\nb" },
		"no thread key":          func(m *Message) { m.ThreadKey = "" },
		"long thread key":        func(m *Message) { m.ThreadKey = strings.Repeat("a", MaxThreadKey+1) },
		"no address":             func(m *Message) { m.FromAddress = "" },
		"long address":           func(m *Message) { m.FromAddress = strings.Repeat("a", MaxFromAddress+1) },
		"long name":              func(m *Message) { m.FromName = strings.Repeat("a", MaxFromName+1) },
		"invalid utf-8 name":     func(m *Message) { m.FromName = "bad\xff" },
		"long subject":           func(m *Message) { m.Subject = strings.Repeat("a", MaxSubject+1) },
		"newline in subject":     func(m *Message) { m.Subject = "a\nb" },
		"long body":              func(m *Message) { m.Body = strings.Repeat("a", MaxBody+1) },
		"invalid utf-8 body":     func(m *Message) { m.Body = "bad\xc3\x28" },
		"nul in body":            func(m *Message) { m.Body = "a\x00b" },
		"escape in body":         func(m *Message) { m.Body = "a\x1bb" },
		"negative attachments":   func(m *Message) { m.Attachments = -1 },
		"too many attachments":   func(m *Message) { m.Attachments = MaxAttachments + 1 },
		"no time":                func(m *Message) { m.OccurredAt = time.Time{} },
		"time before 2000":       func(m *Message) { m.OccurredAt = time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC) },
	}
	for name, change := range cases {
		m := valid()
		change(&m)
		if err := m.Check(); err == nil {
			t.Errorf("%s passed Check", name)
		}
	}
}

func TestMultibyteTextIsBoundedInBytes(t *testing.T) {
	m := valid()
	m.FromName = strings.Repeat("é", MaxFromName/2)
	if err := m.Check(); err != nil {
		t.Fatalf("a name at the byte limit: %v", err)
	}
	m.FromName += "é"
	if err := m.Check(); err == nil {
		t.Fatal("a name over the byte limit passed")
	}
}
