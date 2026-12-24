package integrations

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/integrations/testprovider"
	"taskto.ai/taskto/internal/mail"
)

var emailReplyApp = strings.Replace(replyApp, `["whatsapp", "instagram"]`, `["email", "whatsapp"]`, 1)

type inboxMailbox struct {
	next     uint32
	messages map[uint32]inbound.Message
}

func (m *inboxMailbox) info() imapMailbox { return imapMailbox{UIDValidity: 1, UIDNext: m.next} }
func (m *inboxMailbox) discover(start uint32, _ time.Time) (imapDiscovery, error) {
	var uids []uint32
	for uid := range m.messages {
		if uid >= start {
			uids = append(uids, uid)
		}
	}
	return imapDiscovery{UIDs: uids, Next: m.next}, nil
}
func (*inboxMailbox) arrivals(uids []uint32) (map[uint32]time.Time, error) {
	return arrivedNow(uids), nil
}

func arrivedNow(uids []uint32) map[uint32]time.Time {
	arrived := map[uint32]time.Time{}
	for _, uid := range uids {
		arrived[uid] = time.Now()
	}
	return arrived
}

func (m *inboxMailbox) fetch(uid uint32, _ time.Time) (inbound.Message, error) {
	return m.messages[uid], nil
}
func (*inboxMailbox) close() {}

type emailRig struct {
	*replyRig
	smtp *testprovider.SMTP
	box  *inboxMailbox
}

func newEmailRig(t *testing.T, outgoing bool) *emailRig {
	t.Helper()
	fake := testprovider.NewSMTP(t, false)
	fake.User, fake.Pass = smtpTestLogin, smtpTestPassword
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Egress: &policy})
	e.svc.adjustSMTP = func(c *mail.SMTPConfig) {
		c.Host, c.Port, c.RootCAs = fake.Host(), fake.Port(), fake.RootCAs()
	}
	e.svc.appendSent = func(context.Context, string, string, string, string, []byte) error { return nil }
	accounts := auth.New(e.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	spaces := access.New(e.db, accounts)
	r := &replyRig{env: e, appJSON: emailReplyApp}
	r.apps = apps.New(e.db, spaces).WithPlatform(apps.Platform{ProviderKinds: func(p string) []string {
		if p == emailProvider {
			return []string{"messages"}
		}
		return nil
	}, Messages: e.svc}).WithOutboxPoll(25 * time.Millisecond)
	mux := http.NewServeMux()
	accounts.Routes(mux)
	spaces.Routes(mux)
	e.svc.Routes(mux, accounts, spaces)
	e.svc.HookRoutes(mux)
	r.apps.Routes(mux)
	r.apps.ApprovalRoutes(mux, accounts)
	e.h = accounts.ClientAddr(auth.CSRF(mux))
	e.svc.UseRecords(r.apps)
	e.svc.UseMessages(r.apps, r.apps)
	r.owner, r.ws = e.setup()
	r.space = e.privateSpace(r.owner, r.ws)
	settings := map[string]string{"host": "imap.example.com", "port": "993", "username": smtpTestLogin}
	if outgoing {
		settings["smtp_host"], settings["smtp_port"], settings["from_address"] = "smtp.example.com", "587", smtpTestLogin
	}
	r.in = e.create(r.owner, r.ws, map[string]any{"provider": emailProvider, "name": "mail", "settings": settings, "secrets": map[string]string{"password": smtpTestPassword}})
	if _, err := e.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, r.in.ID, r.space); err != nil {
		t.Fatal(err)
	}
	m := &emailRig{replyRig: r, smtp: fake, box: &inboxMailbox{next: 10, messages: map[uint32]inbound.Message{}}}
	if outgoing {
		r.app, r.approval = r.publish("Inbox")
		m.poll()
	}
	stop := r.apps.StartOutbox(context.Background())
	t.Cleanup(stop)
	return m
}

func (m *emailRig) poll() {
	m.t.Helper()
	open := func(context.Context, Credentials) (mailboxPoll, error) { return m.box, nil }
	if err := m.svc.pollMailboxWith(context.Background(), m.ws, m.in.ID, open); err != nil {
		m.t.Fatal(err)
	}
	m.svc.drainMessages(context.Background())
}

func (m *emailRig) receive(msg inbound.Message) int64 {
	m.t.Helper()
	uid := m.box.next
	m.box.messages[uid] = msg
	m.box.next++
	m.poll()
	return m.latestRecord()
}

func customerMail(id, from, subject string) inbound.Message {
	return inbound.Message{ProviderID: id, Channel: inbound.ChannelEmail, ThreadKey: id, FromAddress: from, Subject: subject, Body: "hello", OccurredAt: time.Now()}
}

func TestAnEmailReplyIsSentOnceFromTheMailboxToTheCustomerAndStampsTheRecord(t *testing.T) {
	m := newEmailRig(t, true)
	record := m.receive(customerMail("<orig.77@customer.example>", "ana@customer.example", "Order 42"))
	expect(t, m.reply(record, "thanks, on our way"), http.StatusOK)
	m.settled("done")
	got := m.smtp.Messages()
	if len(got) != 1 {
		t.Fatalf("%d messages", len(got))
	}
	msg := got[0]
	if msg.From != smtpTestLogin || len(msg.To) != 1 || msg.To[0] != "ana@customer.example" || msg.AuthedAs != smtpTestLogin || !msg.TLS {
		t.Fatalf("envelope %+v", msg)
	}
	for _, want := range []string{"Subject: Re: Order 42\r\n", "In-Reply-To: <orig.77@customer.example>\r\n", "References: <orig.77@customer.example>\r\n", "thanks, on our way"} {
		if !strings.Contains(msg.Data, want) {
			t.Errorf("the message lacks %q:\n%s", want, msg.Data)
		}
	}
	var sent string
	var history int
	if err := m.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM records WHERE id = ?`, record).Scan(&sent); err != nil || sent == "" {
		t.Fatalf("sent: %q %v", sent, err)
	}
	if err := m.db.QueryRow(`SELECT count(*) FROM record_history WHERE record_id = ? AND action = 'message.sent' AND system = ?`, record, fmt.Sprintf("integration:%d", m.in.ID)).Scan(&history); err != nil || history != 1 {
		t.Fatalf("history %d: %v", history, err)
	}
	if m.ledger() != "sent" {
		t.Fatalf("ledger %q", m.ledger())
	}
}

func TestAnEmailReplyWhoseAnswerWasLostAfterTheTextIsUnknownAndNeverSentAgain(t *testing.T) {
	m := newEmailRig(t, true)
	record := m.receive(customerMail("<orig.1@customer.example>", "ana@customer.example", "Hi"))
	m.smtp.DropAfterData = true
	expect(t, m.reply(record, "hello"), http.StatusOK)
	e := m.settled("failed")
	if e.code != string(apierr.CodeIntegrationOutcomeUnknown) || len(m.smtp.Messages()) != 1 || m.ledger() != "unknown" {
		t.Fatalf("entry %+v, %d messages, ledger %q", e, len(m.smtp.Messages()), m.ledger())
	}
	m.smtp.DropAfterData = false
	expectCode(t, m.owner.do(http.MethodPost, m.appsPath(fmt.Sprintf("/%d/effects/%d/retry", m.app.ID, e.id)), map[string]any{}), http.StatusConflict, string(apierr.CodeAppEffectNotRetryable))
	m.replay(e.id)
	again := m.settled("failed")
	if again.code != string(apierr.CodeIntegrationOutcomeUnknown) || len(m.smtp.Messages()) != 1 {
		t.Fatalf("after a replay: entry %+v, %d messages", again, len(m.smtp.Messages()))
	}
	var sent any
	if err := m.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM records WHERE id = ?`, record).Scan(&sent); err != nil || sent != nil {
		t.Fatalf("an unknown outcome stamped the record: %v %v", sent, err)
	}
}

func TestAnEmailReplyToARecordWhoseAddressWasEditedSendsNothing(t *testing.T) {
	m := newEmailRig(t, true)
	record := m.receive(customerMail("<orig.2@customer.example>", "ana@customer.example", "Hi"))
	if _, err := m.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', 'someone@else.example') WHERE id = ?`, record); err != nil {
		t.Fatal(err)
	}
	expect(t, m.reply(record, "hello"), http.StatusOK)
	e := m.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageRefused) || len(m.smtp.Commands()) != 0 {
		t.Fatalf("entry %+v, commands %v", e, m.smtp.Commands())
	}
}

func TestAnEmailReplyAfterTheMailboxLostItsOutgoingSettingsFailsForGoodWithoutAConnection(t *testing.T) {
	m := newEmailRig(t, true)
	record := m.receive(customerMail("<orig.3@customer.example>", "ana@customer.example", "Hi"))
	if _, err := m.db.Exec(`UPDATE integrations SET settings = json_remove(settings, '$.smtp_host', '$.smtp_port', '$.from_address') WHERE id = ?`, m.in.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, m.reply(record, "hello"), http.StatusOK)
	e := m.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageSendUnavailable) || len(m.smtp.Commands()) != 0 || m.ledger() != "failed" {
		t.Fatalf("entry %+v, commands %v, ledger %q", e, m.smtp.Commands(), m.ledger())
	}
}

func TestAnEmailReplyIsNotQueuedWhenTheMailboxLostTheSpaceAfterPublishing(t *testing.T) {
	m := newEmailRig(t, true)
	record := m.receive(customerMail("<orig.4@customer.example>", "ana@customer.example", "Hi"))
	if _, err := m.db.Exec(`DELETE FROM integration_spaces WHERE integration_id = ?`, m.in.ID); err != nil {
		t.Fatal(err)
	}
	expectCode(t, m.reply(record, "hello"), http.StatusConflict, string(apierr.CodeAppIntegrationUnapproved))
	if n := len(m.smtp.Commands()); n != 0 {
		t.Fatalf("%d commands without the mailbox's space", n)
	}
}

func TestAnEmailReplyAppIsNotPublishedWithAMailboxThatOnlyReceives(t *testing.T) {
	m := newEmailRig(t, false)
	app := m.draft("Second inbox")
	m.request(app, m.in.ID)
	rec := m.owner.do(http.MethodPost, m.appsPath(fmt.Sprintf("/%d/publish", app.ID)), map[string]any{"version": app.Version, "acknowledge": []any{}})
	expectCode(t, rec, http.StatusConflict, string(apierr.CodeAppReplyChannel))
}
