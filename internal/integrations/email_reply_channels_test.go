package integrations

import (
	"context"
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
)

func (m *smtpBox) channels(space int64) []string {
	m.e.t.Helper()
	got, err := m.e.svc.ReplyChannels(context.Background(), m.ws, m.in.ID, space)
	if err != nil {
		m.e.t.Fatal(err)
	}
	return got
}

type settingsEdit struct {
	remove []string
	set    map[string]string
	secret string
}

func (m *smtpBox) edit(e settingsEdit) {
	m.e.t.Helper()
	if e.secret != "" {
		if _, err := m.e.svc.store.update(context.Background(), m.ws, m.owner.id, m.in.ID, change{secrets: map[string]string{"password": e.secret}}); err != nil {
			m.e.t.Error(err)
		}
	}
	for _, key := range e.remove {
		if _, err := m.e.db.Exec(`UPDATE integrations SET settings = json_remove(settings, '$.' || ?) WHERE id = ?`, key, m.in.ID); err != nil {
			m.e.t.Error(err)
		}
	}
	for key, value := range e.set {
		if _, err := m.e.db.Exec(`UPDATE integrations SET settings = json_set(settings, '$.' || ?, ?) WHERE id = ?`, key, value, m.in.ID); err != nil {
			m.e.t.Error(err)
		}
	}
}

func TestAMailboxWithCompleteOutgoingSettingsReportsTheEmailChannelAndNothingElse(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	if got := m.channels(m.space); !slices.Equal(got, []string{inbound.ChannelEmail}) {
		t.Fatalf("channels %v", got)
	}
	if got := m.channels(m.space + 100); len(got) != 0 {
		t.Fatalf("a space the mailbox is not allowed in: %v", got)
	}
	if got, err := m.e.svc.ReplyChannels(context.Background(), m.ws+100, m.in.ID, m.space); err != nil || len(got) != 0 {
		t.Fatalf("another workspace: %v %v", got, err)
	}
	if _, err := m.e.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, "2030-01-01T00:00:00.000Z", m.in.ID); err != nil {
		t.Fatal(err)
	}
	if got := m.channels(m.space); len(got) != 0 {
		t.Fatalf("a disabled mailbox: %v", got)
	}
}

func TestAMailboxReportsAReplyChannelExactlyWhenTheSendWouldNotRefuseItsSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit settingsEdit
	}{
		{"no outgoing host", settingsEdit{remove: []string{"smtp_host"}}},
		{"no outgoing port", settingsEdit{remove: []string{"smtp_port"}}},
		{"no sending address", settingsEdit{remove: []string{"from_address"}}},
		{"a port that is neither 465 nor 587", settingsEdit{set: map[string]string{"smtp_port": "25"}}},
		{"none of the three", settingsEdit{remove: []string{"smtp_host", "smtp_port", "from_address"}}},
	} {
		m := newSMTPBox(t, true, "127.0.0.1")
		m.edit(tc.edit)
		if got := m.channels(m.space); len(got) != 0 {
			t.Errorf("%s: channels %v", tc.name, got)
		}
		_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
		wantFailure(t, err, apierr.CodeIntegrationMessageSendUnavailable, true)
		m.untouched()
	}
	m := newSMTPBox(t, false, "127.0.0.1")
	if got := m.channels(m.space); len(got) != 0 {
		t.Errorf("a mailbox that only receives: %v", got)
	}
}

func TestAMailboxWhosePasswordTheServerCannotOpenReportsNoChannelInsteadOfAFailure(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	if _, err := m.e.db.Exec(`UPDATE integration_secrets SET sealed = randomblob(48) WHERE integration_id = ?`, m.in.ID); err != nil {
		t.Fatal(err)
	}
	got, err := m.e.svc.ReplyChannels(context.Background(), m.ws, m.in.ID, m.space)
	if err != nil || len(got) != 0 {
		t.Fatalf("channels %v, error %v", got, err)
	}
}

func TestAWhatsAppIntegrationReportsOnlyWhatsAppAndAMailboxOnlyEmail(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	got, err := r.svc.ReplyChannels(context.Background(), r.ws, r.in.ID, r.space)
	if err != nil || !slices.Equal(got, []string{inbound.ChannelWhatsApp}) {
		t.Fatalf("channels %v, error %v", got, err)
	}
	if _, err := r.db.Exec(`UPDATE integrations SET settings = json_set(settings, '$.smtp_host', 'smtp.example.com', '$.smtp_port', '587', '$.from_address', 'a@example.com') WHERE id = ?`, r.in.ID); err != nil {
		t.Fatal(err)
	}
	got, err = r.svc.ReplyChannels(context.Background(), r.ws, r.in.ID, r.space)
	if err != nil || !slices.Equal(got, []string{inbound.ChannelWhatsApp}) {
		t.Fatalf("a Meta integration with outgoing mail settings: %v, error %v", got, err)
	}
}

func TestAnEmailReplyIsNotSentWhenTheOutgoingSettingsChangeWhileTheServerGrantsTheText(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit settingsEdit
	}{
		{"removed", settingsEdit{remove: []string{"smtp_host", "smtp_port", "from_address"}}},
		{"another sending address", settingsEdit{set: map[string]string{"from_address": "sales@example.com"}}},
		{"another login", settingsEdit{set: map[string]string{"username": "sales@example.com"}}},
		{"another app password", settingsEdit{secret: "another-" + smtpTestPassword}},
		{"another IMAP host", settingsEdit{set: map[string]string{"host": "imap.other.example.com"}}},
		{"another IMAP port", settingsEdit{set: map[string]string{"port": "143"}}},
	} {
		m := newSMTPBox(t, true, "127.0.0.1")
		appends := 0
		m.e.svc.appendSent = func(context.Context, string, string, string, string, []byte) error { appends++; return nil }
		m.smtp.OnDataCommand = func() { m.edit(tc.edit) }
		_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
		wantFailure(t, err, apierr.CodeIntegrationUnavailable, true)
		if len(m.smtp.Messages()) != 0 {
			t.Errorf("%s: the message was accepted after the settings changed", tc.name)
		}
		if appends != 0 {
			t.Errorf("%s: a Sent copy was made after the settings changed", tc.name)
		}
	}
}

func TestASenderAddressTheParserHadToChangeIsNotAReplyAddress(t *testing.T) {
	long := strings.Repeat("a", inbound.MaxFromAddress) + "@customer.example"
	for _, tc := range []struct{ name, from, want string }{
		{"a plain address", "Ana <ana@customer.example>", "ana@customer.example"},
		{"a replacement character in the local part", "\"an\xef\xbf\xbda\" <an\xef\xbf\xbda@customer.example>", "unknown"},
		{"a control character", "<an\x01a@customer.example>", "unknown"},
		{"an address longer than the limit", "<" + long + ">", "unknown"},
	} {
		msg := emailEnvelope(mail.Header{"Message-Id": {"<m@customer.example>"}, "From": {tc.from}}, 1, 1, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if msg.FromAddress != tc.want {
			t.Errorf("%s: address %q, want %q", tc.name, msg.FromAddress, tc.want)
		}
	}
}

func TestAReceiptWhoseAddressIsNotAnAddressSendsNothing(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	_, err := m.send(m.record("<a@customer.example>", "unknown", inbound.ChannelEmail, "Hi"))
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)
	m.untouched()
}

func (m *smtpBox) listed() Integration {
	m.e.t.Helper()
	all := decode[struct {
		Integrations []Integration `json:"integrations"`
	}](m.e.t, m.owner.do(http.MethodGet, wsPath(m.ws, "integrations"), nil)).Integrations
	for _, in := range all {
		if in.ID == m.in.ID {
			one := decode[Integration](m.e.t, m.owner.do(http.MethodGet, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.in.ID)), nil))
			if one.EmailReplies != in.EmailReplies {
				m.e.t.Fatalf("the list says %v and the integration says %v", in.EmailReplies, one.EmailReplies)
			}
			return in
		}
	}
	m.e.t.Fatal("the mailbox is not listed")
	return Integration{}
}

func TestTheAdminsListSaysAMailboxCanReplyExactlyWhenItReportsTheEmailChannel(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit settingsEdit
		want bool
	}{
		{"complete on 587", settingsEdit{}, true},
		{"complete on 465", settingsEdit{set: map[string]string{"smtp_port": "465"}}, true},
		{"no outgoing host", settingsEdit{remove: []string{"smtp_host"}}, false},
		{"no outgoing port", settingsEdit{remove: []string{"smtp_port"}}, false},
		{"no sending address", settingsEdit{remove: []string{"from_address"}}, false},
		{"no login", settingsEdit{remove: []string{"username"}}, false},
		{"a port that is neither 465 nor 587", settingsEdit{set: map[string]string{"smtp_port": "25"}}, false},
		{"none of the three", settingsEdit{remove: []string{"smtp_host", "smtp_port", "from_address"}}, false},
	} {
		m := newSMTPBox(t, true, "127.0.0.1")
		m.edit(tc.edit)
		listed := m.listed().EmailReplies
		channel := len(m.channels(m.space)) == 1
		if listed != tc.want || channel != tc.want {
			t.Errorf("%s: the list says %v, the reply channel says %v, want %v", tc.name, listed, channel, tc.want)
		}
	}
	m := newSMTPBox(t, false, "127.0.0.1")
	if m.listed().EmailReplies {
		t.Error("a mailbox that only receives is listed as able to reply")
	}
}

func TestTheAdminsListDoesNotSayASwitchedOffOrNonMailboxIntegrationCanReply(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	expect(t, m.owner.do(http.MethodPatch, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.in.ID)), map[string]any{"disabled": true}), http.StatusOK)
	if m.listed().EmailReplies {
		t.Error("a switched off mailbox is listed as able to reply")
	}
	complete := map[string]string{"smtp_host": "smtp.example.com", "smtp_port": "587", "from_address": "a@example.com", "username": "a@example.com"}
	for _, provider := range []string{"stripe", "meta"} {
		other := record{Integration: Integration{Provider: provider, Settings: complete, Secrets: map[string]string{"password": secretSet}}}
		if m.e.svc.view(context.Background(), other, nil).EmailReplies {
			t.Errorf("a %s integration is listed as able to reply by email", provider)
		}
	}
}

func TestTheAdminsListDoesNotSayAMailboxWithoutASavedPasswordCanReply(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	complete := map[string]string{"smtp_host": "smtp.example.com", "smtp_port": "587", "from_address": "a@example.com", "username": "a@example.com"}
	for state, want := range map[string]bool{secretSet: true, secretNotSet: false} {
		box := record{Integration: Integration{Provider: emailProvider, Settings: complete, Secrets: map[string]string{"password": state}}}
		if got := m.e.svc.view(context.Background(), box, nil).EmailReplies; got != want {
			t.Errorf("a password that is %q: %v", state, got)
		}
	}
}

func TestTheAdminsListDoesNotSayAMailboxWhoseSavedPasswordCannotBeOpenedCanReply(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	if !m.listed().EmailReplies || len(m.channels(m.space)) != 1 {
		t.Fatal("the mailbox cannot reply before its password is damaged")
	}
	if _, err := m.e.db.Exec(`UPDATE integration_secrets SET sealed = X'0102' WHERE integration_id = ? AND name = 'password'`, m.in.ID); err != nil {
		t.Fatal(err)
	}
	if m.listed().EmailReplies || len(m.channels(m.space)) != 0 {
		t.Errorf("the list says %v and the reply channel has %v for a password that cannot be opened", m.listed().EmailReplies, m.channels(m.space))
	}
}

func TestOutgoingSettingsAreNotCompleteWithoutAPassword(t *testing.T) {
	full := map[string]string{"smtp_host": "smtp.example.com", "smtp_port": "465", "from_address": "a@example.com", "username": "a@example.com"}
	if !outgoingComplete(full, true) || outgoingComplete(full, false) {
		t.Error("the password decides")
	}
}
