package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/integrations/testprovider"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/msgsend"
)

const (
	smtpTestLogin    = "support@example.com"
	smtpTestPassword = "mailbox-app-password"
)

type smtpBox struct {
	e       *env
	owner   *client
	ws      int64
	space   int64
	in      Integration
	app     int64
	smtp    *testprovider.SMTP
	counter int
}

func newSMTPBox(t *testing.T, smtpSettings bool, policy string) *smtpBox {
	t.Helper()
	return newSMTPBoxOnPort(t, smtpSettings, policy, "587")
}

func newSMTPBoxOnPort(t *testing.T, smtpSettings bool, policy, port string) *smtpBox {
	t.Helper()
	p := egress.MustParse(policy)
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Egress: &p})
	owner, ws := e.setup()
	m := &smtpBox{e: e, owner: owner, ws: ws, space: e.privateSpace(owner, ws), smtp: testprovider.NewSMTP(t, port == "465")}
	m.smtp.User, m.smtp.Pass = smtpTestLogin, smtpTestPassword
	settings := map[string]string{"host": "imap.example.com", "port": "993", "username": smtpTestLogin}
	if smtpSettings {
		settings["smtp_host"], settings["smtp_port"], settings["from_address"] = "smtp.example.com", port, smtpTestLogin
	}
	m.in = e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": settings, "secrets": map[string]string{"password": smtpTestPassword}})
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, []any{m.in.ID, m.space}},
		{`INSERT INTO apps (space_id, name, definition) VALUES (?, 'App', '{}')`, []any{m.space}},
	} {
		res, err := e.db.Exec(q.sql, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		m.app, _ = res.LastInsertId()
	}
	e.svc.adjustSMTP = func(c *mail.SMTPConfig) {
		c.Host, c.Port, c.RootCAs = m.smtp.Host(), m.smtp.Port(), m.smtp.RootCAs()
	}
	e.svc.appendSent = func(context.Context, string, string, string, string, []byte) error { return nil }
	return m
}

func (m *smtpBox) record(providerID, replyTo, channel string, subject any) msgsend.Request {
	m.e.t.Helper()
	m.counter++
	if _, err := m.e.db.Exec(`INSERT INTO records (collection_id, data, declared, created_by) SELECT c.id, '{}', c.version, ? FROM record_collections c WHERE c.app_id = ? AND c.name = 'records'`, m.owner.id, m.app); err != nil {
		m.e.t.Fatal(err)
	}
	var row int64
	if err := m.e.db.QueryRow(`SELECT max(id) FROM records`).Scan(&row); err != nil {
		m.e.t.Fatal(err)
	}
	if _, err := m.e.db.Exec(`INSERT INTO app_message_receipts (app_id, integration_id, provider_message_id, row_id, channel, reply_to, subject) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.app, m.in.ID, providerID, row, channel, replyTo, subject); err != nil {
		m.e.t.Fatal(err)
	}
	return msgsend.Request{WorkspaceID: m.ws, IntegrationID: m.in.ID, SpaceID: m.space, AppID: m.app, RecordID: row, EffectID: int64(m.counter),
		Slot: "inbox", Channel: channel, To: replyTo, Text: "Thanks, we are on it."}
}

func (m *smtpBox) send(req msgsend.Request) (msgsend.Sent, error) {
	return m.e.svc.SendMessage(context.Background(), req)
}

func wantFailure(t *testing.T, err error, code apierr.Code, definite bool) {
	t.Helper()
	var failure *msgsend.Error
	if !errors.As(err, &failure) || failure.Code != code || failure.Definite != definite {
		t.Fatalf("error = %v, want %s definite=%v", err, code, definite)
	}
	if err.Error() != string(code) {
		t.Fatalf("the error says more than its code: %q", err.Error())
	}
}

func (m *smtpBox) untouched() {
	m.e.t.Helper()
	if cmds := m.smtp.Commands(); len(cmds) != 0 {
		m.e.t.Fatalf("the mail server was contacted: %v", cmds)
	}
}

func TestEmailReplyLeavesFromTheMailboxThreadedUnderTheCustomersMessage(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	req := m.record("<orig.77@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42")
	sent, err := m.send(req)
	if err != nil {
		t.Fatal(err)
	}
	got := m.smtp.Messages()
	if len(got) != 1 {
		t.Fatalf("the server got %d messages", len(got))
	}
	msg := got[0]
	if msg.From != smtpTestLogin || len(msg.To) != 1 || msg.To[0] != "ana@customer.example" || msg.AuthedAs != smtpTestLogin || !msg.TLS {
		t.Fatalf("envelope %+v", msg)
	}
	for _, want := range []string{"Subject: Re: Order 42\r\n", "In-Reply-To: <orig.77@customer.example>\r\n", "References: <orig.77@customer.example>\r\n",
		"From: <" + smtpTestLogin + ">\r\n", "Message-ID: " + sent.ProviderID + "\r\n"} {
		if !strings.Contains(msg.Data, want) {
			t.Errorf("the message lacks %q:\n%s", want, msg.Data)
		}
	}
	if !mail.ValidMessageID(sent.ProviderID) || !strings.HasSuffix(sent.ProviderID, "@example.com>") {
		t.Errorf("provider id %q", sent.ProviderID)
	}
	if !strings.Contains(msg.Data, "Thanks, we are on it.") {
		t.Errorf("the text is missing:\n%s", msg.Data)
	}
}

func TestEmailReplySubjects(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	for _, tc := range []struct {
		stored  any
		subject string
	}{
		{"Re: Order 42", "Subject: Re: Order 42\r\n"},
		{"RE: Order 42", "Subject: RE: Order 42\r\n"},
		{"  Order\t 42  ", "Subject: Re: Order 42\r\n"},
		{nil, "Subject: Re:\r\n"},
	} {
		before := len(m.smtp.Messages())
		if _, err := m.send(m.record(fmt.Sprintf("<s%d@customer.example>", m.counter), "ana@customer.example", inbound.ChannelEmail, tc.stored)); err != nil {
			t.Fatal(err)
		}
		got := m.smtp.Messages()
		if len(got) != before+1 || !strings.Contains(got[before].Data, tc.subject) {
			t.Errorf("stored %v: want %q in\n%s", tc.stored, tc.subject, got[len(got)-1].Data)
		}
	}
	long := strings.Repeat("á", 600)
	if _, err := m.send(m.record("<long@customer.example>", "ana@customer.example", inbound.ChannelEmail, long[:998])); err != nil {
		t.Fatal(err)
	}
	if got := replySubject(long[:998]); len(got) > maxReplySubject || !strings.HasPrefix(got, "Re: á") {
		t.Errorf("a long subject became %d bytes", len(got))
	}
}

func TestEmailReplyWithoutAUsableMessageIDIsStillAReply(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	for _, id := range []string{"sha256:abcdef", "no-brackets@example.com", "<bad id@example.com>"} {
		if _, err := m.send(m.record(id, "ana@customer.example", inbound.ChannelEmail, "Hi")); err != nil {
			t.Fatal(err)
		}
	}
	for i, msg := range m.smtp.Messages() {
		if strings.Contains(msg.Data, "In-Reply-To") || strings.Contains(msg.Data, "References") {
			t.Errorf("message %d carries threading from an id that isn't one:\n%s", i, msg.Data)
		}
	}
}

func TestAMailboxWithoutOutgoingSettingsSaysItCannotSend(t *testing.T) {
	m := newSMTPBox(t, false, "127.0.0.1")
	_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	wantFailure(t, err, apierr.CodeIntegrationMessageSendUnavailable, true)
	m.untouched()
}

func TestEmailReplyOnlyGoesToTheAddressTheMessageCameFrom(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")
	edited := req
	edited.To = "someone.else@elsewhere.example"
	_, err := m.send(edited)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)

	whatsapp := m.record("<b@customer.example>", "ana@customer.example", inbound.ChannelWhatsApp, nil)
	whatsapp.Channel = inbound.ChannelEmail
	_, err = m.send(whatsapp)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)

	otherRecord := req
	otherRecord.RecordID += 1000
	_, err = m.send(otherRecord)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)

	otherApp := req
	otherApp.AppID += 1000
	_, err = m.send(otherApp)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)

	channel := req
	channel.Channel = inbound.ChannelWhatsApp
	_, err = m.send(channel)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)

	for i, to := range []string{"Ana <ana@customer.example>", "ana@customer.example,bob@customer.example", "ana@customer.example\r\nBcc: x@y.example"} {
		bad := m.record(fmt.Sprintf("<c%d@customer.example>", i), to, inbound.ChannelEmail, nil)
		_, err = m.send(bad)
		wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)
	}
	m.untouched()
}

func TestEmailReplyIsRefusedForARecordOrAppTheOnlyReceiptIsNotOf(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")

	otherRecord := req
	otherRecord.RecordID += 1000
	_, err := m.send(otherRecord)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)

	otherApp := req
	otherApp.AppID += 1000
	_, err = m.send(otherApp)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)
	m.untouched()
}

func TestEmailReplyTextIsBounded(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")
	for _, text := range []string{"", "  \n ", strings.Repeat("a", maxEmailReplyLen+1), "bad \xff utf8"} {
		req.Text = text
		_, err := m.send(req)
		wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)
	}
	m.untouched()
	req.Text = strings.Repeat("á", maxEmailReplyLen)
	if _, err := m.send(req); err != nil {
		t.Fatal(err)
	}
}

func TestEmailReplyIsRefusedOutsideTheIntegrationsWorkspaceAndSpaces(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")
	other := req
	other.WorkspaceID++
	_, err := m.send(other)
	wantFailure(t, err, apierr.CodeIntegrationUnavailable, true)
	other = req
	other.SpaceID += 1000
	_, err = m.send(other)
	wantFailure(t, err, apierr.CodeIntegrationUnavailable, true)
	if _, err := m.e.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, "2030-01-01T00:00:00.000Z", m.in.ID); err != nil {
		t.Fatal(err)
	}
	_, err = m.send(req)
	wantFailure(t, err, apierr.CodeIntegrationUnavailable, true)
	m.untouched()
}

func TestEmailReplyFailuresBeforeTheMessageAreDefiniteWithACode(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(*smtpBox)
		code  apierr.Code
	}{
		"the sign-in is refused":      {func(m *smtpBox) { m.smtp.Pass = "changed" }, apierr.CodeIntegrationCredentialsRefused},
		"the recipient is refused":    {func(m *smtpBox) { m.smtp.RejectRcpt = "550 5.1.1 no such user" }, apierr.CodeIntegrationMessageRefused},
		"nothing listens":             {func(m *smtpBox) { m.smtp.Close() }, apierr.CodeIntegrationUnreachable},
		"the server has no STARTTLS":  {func(m *smtpBox) { m.smtp.NoSTARTTLS = true }, apierr.CodeIntegrationUnreachable},
		"the sign-in echoes the data": {func(m *smtpBox) { m.smtp.Pass, m.smtp.EchoAuth = "changed", true }, apierr.CodeIntegrationCredentialsRefused},
	} {
		t.Run(name, func(t *testing.T) {
			m := newSMTPBox(t, true, "127.0.0.1")
			tc.setup(m)
			_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
			wantFailure(t, err, tc.code, true)
			if len(m.smtp.Messages()) != 0 {
				t.Fatal("a message was delivered")
			}
			if strings.Contains(fmt.Sprint(err), smtpTestPassword) || strings.Contains(m.e.logs.String(), smtpTestPassword) {
				t.Fatal("the password leaked")
			}
		})
	}
}

func TestEmailReplyWhoseOutcomeIsUnknownIsNeverDefiniteAndSentOnce(t *testing.T) {
	for name, setup := range map[string]func(*testprovider.SMTP){
		"the connection drops after the text":  func(s *testprovider.SMTP) { s.DropAfterData = true },
		"the server answers the text with 4xx": func(s *testprovider.SMTP) { s.RejectData = "451 4.3.0 try later" },
	} {
		t.Run(name, func(t *testing.T) {
			m := newSMTPBox(t, true, "127.0.0.1")
			setup(m.smtp)
			_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
			wantFailure(t, err, apierr.CodeIntegrationOutcomeUnknown, false)
			datas := 0
			for _, c := range m.smtp.Commands() {
				if c == "DATA" {
					datas++
				}
			}
			if datas != 1 {
				t.Fatalf("the server saw %d DATA commands, want exactly 1", datas)
			}
		})
	}
}

func TestEmailReplyThatTimesOutMidMessageIsUnknown(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	m.e.svc.adjustSMTP = func(c *mail.SMTPConfig) {
		c.Host, c.Port, c.RootCAs = m.smtp.Host(), m.smtp.Port(), m.smtp.RootCAs()
		c.Timeout = 300 * time.Millisecond
	}
	m.smtp.HangAfterData = true
	_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	wantFailure(t, err, apierr.CodeIntegrationOutcomeUnknown, false)
}

func TestEmailReplyRefusesAPrivateAddressUnderThePublicPolicy(t *testing.T) {
	m := newSMTPBox(t, true, "public")
	m.e.svc.adjustSMTP = func(c *mail.SMTPConfig) { c.Host, c.Port, c.RootCAs = "localhost", m.smtp.Port(), m.smtp.RootCAs() }
	_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	wantFailure(t, err, apierr.CodeIntegrationUnreachable, true)
	m.untouched()
}

func TestEmailRemoteCheckKeepsTheEgressRefusalCodeForSMTP(t *testing.T) {
	m := newSMTPBox(t, true, "public")
	m.e.svc.adjustSMTP = func(c *mail.SMTPConfig) { c.Host, c.Port, c.RootCAs = "localhost", m.smtp.Port(), m.smtp.RootCAs() }
	m.e.svc.imapCheck = func(context.Context, string, string, string, string, string) imapCheckResult { return imapCheckOK }
	rec := m.owner.do(http.MethodPost, wsPath(m.ws, fmt.Sprintf("integrations/%d/check", m.in.ID)), nil)
	expect(t, rec, http.StatusOK)
	got := decode[CheckResult](t, rec)
	if got.OK || !got.Remote || got.Code != apierr.CodeEgressRefused {
		t.Fatalf("result = %+v", got)
	}
	m.untouched()
}

func TestEmailReplyUsesTheEncryptedPortForTheSettingsPort(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	var seen []mail.SMTPConfig
	m.e.svc.adjustSMTP = func(c *mail.SMTPConfig) {
		seen = append(seen, *c)
		c.Host, c.Port, c.RootCAs = m.smtp.Host(), m.smtp.Port(), m.smtp.RootCAs()
	}
	if _, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Security != mail.STARTTLS || seen[0].Port != 587 || seen[0].Hello != "taskto.example.test" {
		t.Fatalf("587 configured as %+v", seen)
	}
	for port, want := range map[string]mail.Security{"465": mail.TLS, "587": mail.STARTTLS} {
		got, ok := m.e.svc.smtpConfig(Credentials{Settings: map[string]string{"smtp_host": "smtp.example.com", "smtp_port": port, "from_address": smtpTestLogin, "username": smtpTestLogin}, Extra: map[string]Secret{"password": "p"}})
		if !ok || got.Security != want {
			t.Errorf("port %s: %+v %v", port, got, ok)
		}
	}
	for _, port := range []string{"25", "2525", "", "0587", "587 "} {
		if _, ok := m.e.svc.smtpConfig(Credentials{Settings: map[string]string{"smtp_host": "smtp.example.com", "smtp_port": port, "from_address": smtpTestLogin, "username": smtpTestLogin}, Extra: map[string]Secret{"password": "p"}}); ok {
			t.Errorf("port %q accepted", port)
		}
	}
}

func TestEmailIMAPSMTPSettingsAreAllOrNone(t *testing.T) {
	p := Lookup("email_imap")
	base := func() map[string]string {
		return map[string]string{"host": "imap.example.com", "port": "993", "username": smtpTestLogin, "folder": "INBOX"}
	}
	full := func() map[string]string {
		s := base()
		s["smtp_host"], s["smtp_port"], s["from_address"] = "smtp.example.com", "465", smtpTestLogin
		return s
	}
	if checkSettings(p, base()) != nil || checkSettings(p, full()) != nil {
		t.Fatal("valid settings refused")
	}
	for _, drop := range []string{"smtp_host", "smtp_port", "from_address"} {
		s := full()
		delete(s, drop)
		if checkSettings(p, s) == nil {
			t.Errorf("settings without %s accepted", drop)
		}
	}
	for name, change := range map[string][2]string{"a bad port": {"smtp_port", "25"}, "a name in the address": {"from_address", "Support <support@example.com>"},
		"an address with no host": {"from_address", "support"}, "an IP address": {"smtp_host", "10.0.0.1"}, "an empty host": {"smtp_host", ""}} {
		s := full()
		s[change[0]] = change[1]
		if checkSettings(p, s) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if got := normalizeSettings(p, map[string]string{"host": "IMAP.EXAMPLE.COM", "smtp_host": "SMTP.Example.COM"}); got["smtp_host"] != "smtp.example.com" {
		t.Errorf("smtp_host not normalized: %v", got)
	}
	if _, set := normalizeSettings(p, base())["smtp_host"]; set {
		t.Error("an absent smtp_host was made present")
	}
}

func TestEmailRemoteCheckAlsoSignsInToSMTPWhenConfigured(t *testing.T) {
	for _, tc := range []struct {
		name         string
		smtpSettings bool
		smtpPass     string
		want         CheckResult
		contacted    bool
	}{
		{"configured and fine", true, smtpTestPassword, CheckResult{OK: true, Remote: true}, true},
		{"configured and refused", true, "changed", CheckResult{Remote: true, Code: apierr.CodeIntegrationCredentialsRefused}, true},
		{"not configured", false, "", CheckResult{OK: true, Remote: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newSMTPBox(t, tc.smtpSettings, "127.0.0.1")
			if tc.smtpPass != "" {
				m.smtp.Pass = tc.smtpPass
			}
			m.e.svc.imapCheck = func(context.Context, string, string, string, string, string) imapCheckResult { return imapCheckOK }
			rec := m.owner.do(http.MethodPost, wsPath(m.ws, fmt.Sprintf("integrations/%d/check", m.in.ID)), nil)
			expect(t, rec, http.StatusOK)
			got := decode[CheckResult](t, rec)
			if got.OK != tc.want.OK || got.Remote != tc.want.Remote || got.Code != tc.want.Code {
				t.Fatalf("result = %+v, want %+v", got, tc.want)
			}
			cmds := strings.Join(m.smtp.Commands(), " ")
			if tc.contacted != (cmds != "") || strings.Contains(cmds, "MAIL") || len(m.smtp.Messages()) != 0 {
				t.Fatalf("smtp commands %q", cmds)
			}
			if tc.contacted && !strings.Contains(cmds, "QUIT") {
				t.Fatalf("the check didn't quit: %q", cmds)
			}
		})
	}
}

func TestEmailSMTPConfigNeedsEveryPiece(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	full := func() Credentials {
		return Credentials{Settings: map[string]string{"smtp_host": "smtp.example.com", "smtp_port": "587", "from_address": smtpTestLogin, "username": smtpTestLogin},
			Extra: map[string]Secret{"password": "p"}}
	}
	if _, ok := m.e.svc.smtpConfig(full()); !ok {
		t.Fatal("complete credentials refused")
	}
	for _, drop := range []string{"smtp_host", "smtp_port", "from_address", "username"} {
		c := full()
		delete(c.Settings, drop)
		if _, ok := m.e.svc.smtpConfig(c); ok {
			t.Errorf("credentials without %s accepted", drop)
		}
	}
	c := full()
	delete(c.Extra, "password")
	if _, ok := m.e.svc.smtpConfig(c); ok {
		t.Error("credentials without a password accepted")
	}
}

func (m *smtpBox) secondMailbox() Integration {
	m.e.t.Helper()
	settings := map[string]string{"host": "imap.example.com", "port": "993", "username": smtpTestLogin,
		"smtp_host": "smtp.example.com", "smtp_port": "587", "from_address": smtpTestLogin}
	in := m.e.create(m.owner, m.ws, map[string]any{"provider": "email_imap", "name": "second", "settings": settings, "secrets": map[string]string{"password": smtpTestPassword}})
	if _, err := m.e.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, in.ID, m.space); err != nil {
		m.e.t.Fatal(err)
	}
	return in
}

func TestEmailReplyIsRefusedThroughAnotherMailboxThanTheOneThatReceivedIt(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	req := m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi")
	req.IntegrationID = m.secondMailbox().ID
	_, err := m.send(req)
	wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)
	m.untouched()
}

func longestLine(data string) int {
	longest := 0
	for _, line := range strings.Split(data, "\r\n") {
		longest = max(longest, len(line))
	}
	return longest
}

func TestEmailReplySubjectStaysWithinTheLineLimitOnTheWire(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	for name, subject := range map[string]string{
		"non-ASCII":         strings.Repeat("á", 499),
		"ASCII with spaces": strings.Repeat("word ", 199),
		"ASCII one word":    strings.Repeat("w", 990),
	} {
		before := len(m.smtp.Messages())
		if _, err := m.send(m.record(fmt.Sprintf("<line%d@customer.example>", m.counter), "ana@customer.example", inbound.ChannelEmail, subject)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		data := m.smtp.Messages()[before].Data
		if got := longestLine(data); got > 998 {
			t.Errorf("%s: a line of %d bytes", name, got)
		}
	}
}

func TestEmailReplyIsRefusedToAnAddressWithControlOrFormatCharacters(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	for i, to := range []string{"ana\u0085x@customer.example", "ana\u009fx@customer.example", "ana\u200bx@customer.example", "ana\u2028x@customer.example", "ana\u202ex@customer.example"} {
		_, err := m.send(m.record(fmt.Sprintf("<d%d@customer.example>", i), to, inbound.ChannelEmail, nil))
		wantFailure(t, err, apierr.CodeIntegrationMessageRefused, true)
	}
	m.untouched()
}

func TestEmailReplyIsNotSentWhenTheMailboxIsDisabledWhileTheSendWaits(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	m.smtp.OnRcpt = func() {
		if _, err := m.e.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, "2030-01-01T00:00:00.000Z", m.in.ID); err != nil {
			t.Error(err)
		}
	}
	_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	wantFailure(t, err, apierr.CodeIntegrationUnavailable, true)
	if len(m.smtp.Messages()) != 0 {
		t.Fatalf("the message went out after the mailbox was disabled: %v", m.smtp.Commands())
	}
}

func TestEmailReplyAcceptedByTheServerIsSentEvenWhenQuitFails(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	m.smtp.CloseWithoutQuitReply = true
	sent, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	if err != nil || sent.ProviderID == "" {
		t.Fatalf("send: %+v %v", sent, err)
	}
	datas := 0
	for _, c := range m.smtp.Commands() {
		if c == "DATA" {
			datas++
		}
	}
	if datas != 1 || len(m.smtp.Messages()) != 1 {
		t.Fatalf("DATA commands %d, messages %d", datas, len(m.smtp.Messages()))
	}
}

func TestEmailReplyFromAnAddressWithADomainLiteralIsStillSent(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	m.e.svc.adjustSMTP = func(c *mail.SMTPConfig) {
		c.Host, c.Port, c.RootCAs = m.smtp.Host(), m.smtp.Port(), m.smtp.RootCAs()
		c.From = "support@[192.0.2.1]"
	}
	sent, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	if err != nil || !mail.ValidMessageID(sent.ProviderID) || len(m.smtp.Messages()) != 1 {
		t.Fatalf("send: %+v %v", sent, err)
	}
}

func TestEmailIMAPOutgoingServerChangeRequiresPassword(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	settings := map[string]string{"host": "mail.example.com", "port": "993", "username": "first@example.com",
		"smtp_host": "smtp.example.com", "smtp_port": "587", "from_address": "first@example.com"}
	in := e.create(owner, ws, map[string]any{
		"provider": "email_imap", "name": "mail", "settings": settings,
		"secrets": map[string]string{"password": "app-password"},
	})
	path := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	settings["from_address"] = "first@example.com"
	settings["smtp_port"] = "465"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusOK)
	settings["smtp_host"] = "elsewhere.example.net"
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPatch, path, map[string]any{
		"settings": settings, "secrets": map[string]string{"password": "new-app-password"},
	}), http.StatusOK)
}

func TestEmailReplyIsNotSentWhenTheMailboxIsDisabledWhileTheServerGrantsTheText(t *testing.T) {
	m := newSMTPBox(t, true, "127.0.0.1")
	m.smtp.OnDataCommand = func() {
		if _, err := m.e.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, "2030-01-01T00:00:00.000Z", m.in.ID); err != nil {
			t.Error(err)
		}
	}
	_, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Hi"))
	wantFailure(t, err, apierr.CodeIntegrationUnavailable, true)
	if len(m.smtp.Messages()) != 0 {
		t.Fatal("the message was accepted after the mailbox was disabled")
	}
}

func TestEmailRecipientRefusesControlFormatAndSeparatorCharacters(t *testing.T) {
	for _, r := range []rune{0x85, 0x9f, 0x200b, 0x202e, 0x2028, 0x2029} {
		to := "ana" + string(r) + "x@customer.example"
		receipt := emailReceipt{channel: inbound.ChannelEmail, replyTo: to}
		if _, ok := emailRecipient(receipt, msgsend.Request{Channel: inbound.ChannelEmail, To: to}); ok {
			t.Errorf("U+%04X was accepted", r)
		}
	}
	receipt := emailReceipt{channel: inbound.ChannelEmail, replyTo: "josé@customer.example"}
	if _, ok := emailRecipient(receipt, msgsend.Request{Channel: inbound.ChannelEmail, To: "josé@customer.example"}); !ok {
		t.Error("a letter with an accent was refused")
	}
}

func TestEmailReplySubjectIsCutAtTwoHundredBytesAndPutOnTheWireAsCut(t *testing.T) {
	if got := replySubject(strings.Repeat("a", 990)); len(got) != 200 {
		t.Fatalf("the subject is %d bytes", len(got))
	}
	m := newSMTPBox(t, true, "127.0.0.1")
	if _, err := m.send(m.record("<cut@customer.example>", "ana@customer.example", inbound.ChannelEmail, strings.Repeat("w", 990))); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.ReplaceAll(m.smtp.Messages()[0].Data, "\r\n ", " "), "\r\n") {
		if strings.HasPrefix(line, "Subject: ") && len(line) != len("Subject: ")+200 {
			t.Fatalf("the Subject line is %d bytes", len(line))
		}
	}
}

func TestEmailReplyOnPort465IsSentOverImplicitTLSAndOncePerReply(t *testing.T) {
	m := newSMTPBoxOnPort(t, true, "127.0.0.1", "465")
	if !m.smtp.Implicit() {
		t.Fatal("the fake mail server does not speak implicit TLS")
	}
	var seen []mail.SMTPConfig
	adjust := m.e.svc.adjustSMTP
	m.e.svc.adjustSMTP = func(c *mail.SMTPConfig) {
		seen = append(seen, *c)
		adjust(c)
	}
	sent, err := m.send(m.record("<a@customer.example>", "ana@customer.example", inbound.ChannelEmail, "Order 42"))
	if err != nil || sent.ProviderID == "" {
		t.Fatalf("send: %+v %v", sent, err)
	}
	if len(seen) != 1 || seen[0].Security != mail.TLS || seen[0].Port != 465 || seen[0].Hello != "taskto.example.test" {
		t.Fatalf("port 465 configured as %+v", seen)
	}
	got := m.smtp.Messages()
	if len(got) != 1 || !got[0].TLS || got[0].AuthedAs != smtpTestLogin || got[0].To[0] != "ana@customer.example" {
		t.Fatalf("the server got %+v", got)
	}
	if !strings.Contains(got[0].Data, "Subject: Re: Order 42\r\n") || !strings.Contains(got[0].Data, "In-Reply-To: <a@customer.example>\r\n") {
		t.Errorf("the message lacks its subject or threading:\n%s", got[0].Data)
	}
}
