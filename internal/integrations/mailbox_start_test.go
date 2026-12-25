package integrations

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
)

const mailAppJSON = `{"components":[{"id":"root","component":"Text","text":"Inbox"}],
	"collection":{"fields":[{"name":"sender","type":"string"},{"name":"subject","type":"string"}%s]},
	"actions":{"add":{"kind":"insert"}},
	"integrations":{"inbox":{"kind":"messages","on":{"message.received":{"set":{"sender":{"from":"from_address"},"subject":{"from":"subject"}%s}}}}}}`

type mailRig struct {
	*env
	owner      *client
	ws         int64
	space      int64
	in         Integration
	apps       *apps.Service
	user       *imapmemserver.User
	client     imapCheckClient
	host, port string
	sent       int
}

func newMailRig(t *testing.T) *mailRig {
	t.Helper()
	e := newEnv(t, "")
	accounts := auth.New(e.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	spaces := access.New(e.db, accounts)
	m := &mailRig{env: e}
	m.apps = apps.New(e.db, spaces).WithPlatform(apps.Platform{ProviderKinds: func(p string) []string {
		if p == emailProvider {
			return []string{KindMessages}
		}
		return nil
	}})
	mux := http.NewServeMux()
	accounts.Routes(mux)
	spaces.Routes(mux)
	e.svc.Routes(mux, accounts, spaces)
	m.apps.Routes(mux)
	m.apps.ApprovalRoutes(mux, accounts)
	e.h = accounts.ClientAddr(auth.CSRF(mux))
	e.svc.UseMessages(m.apps, m.apps)
	m.owner, m.ws = e.setup()
	m.space = e.privateSpace(m.owner, m.ws)
	m.in = e.create(m.owner, m.ws, map[string]any{"provider": emailProvider, "name": "mail", "settings": mailSettings("INBOX"), "secrets": map[string]string{"password": "password"}})
	if _, err := e.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, m.in.ID, m.space); err != nil {
		t.Fatal(err)
	}
	m.serve()
	return m
}

func mailSettings(folder string) map[string]string {
	return map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com", "folder": folder}
}

func (m *mailRig) serve() {
	m.t.Helper()
	certServer := httptest.NewTLSServer(nil)
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		m.t.Fatal(err)
	}
	memory := imapmemserver.New()
	m.user = imapmemserver.NewUser("user@example.com", "password")
	m.folder("INBOX")
	memory.AddUser(m.user)
	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memory.NewSession(), nil, nil
		},
		Logger: log.New(io.Discard, "", 0),
	})
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	m.t.Cleanup(func() { _ = server.Close(); <-done })
	if m.host, m.port, err = net.SplitHostPort(listener.Addr().String()); err != nil {
		m.t.Fatal(err)
	}
	m.client = imapCheckClient{dialer: egress.Dialer{Policy: egress.MustParse("any")}, roots: roots}
}

func (m *mailRig) folder(name string) {
	m.t.Helper()
	if err := m.user.Create(name, nil); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mailRig) arrive(folder, subject string, at time.Time) {
	m.t.Helper()
	m.sent++
	raw := fmt.Sprintf("From: ada@example.test\r\nSubject: %s\r\nMessage-ID: <%d@example.test>\r\n\r\nhello", subject, m.sent)
	if _, err := m.user.Append(folder, bytes.NewReader([]byte(raw)), &imap.AppendOptions{Time: at}); err != nil {
		m.t.Fatal(err)
	}
}

type mailApp struct {
	path     string
	slot     string
	id       int64
	version  int64
	approval int64
}

func mailDefinition(t *testing.T, field, set string) any {
	t.Helper()
	var def any
	if err := json.Unmarshal(fmt.Appendf(nil, mailAppJSON, field, set), &def); err != nil {
		t.Fatal(err)
	}
	return def
}

func (m *mailRig) draft(name string) *mailApp {
	m.t.Helper()
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d/apps", m.ws, m.space)
	rec := m.owner.do(http.MethodPost, base, map[string]any{"name": name, "definition": mailDefinition(m.t, "", "")})
	expect(m.t, rec, http.StatusCreated)
	app := decode[apps.App](m.t, rec)
	return &mailApp{path: fmt.Sprintf("%s/%d", base, app.ID), slot: "inbox", id: app.ID, version: app.Version}
}

func (m *mailRig) approve(a *mailApp) {
	m.t.Helper()
	rec := m.owner.do(http.MethodGet, a.path+"/integrations", nil)
	expect(m.t, rec, http.StatusOK)
	status := decode[apps.IntegrationStatus](m.t, rec)
	rec = m.owner.do(http.MethodPost, a.path+"/integrations/"+a.slot+"/request", map[string]any{"contract_hash": status.Slots[0].ContractHash})
	expect(m.t, rec, http.StatusOK)
	a.approval = decode[apps.IntegrationApproval](m.t, rec).ID
	expect(m.t, m.owner.do(http.MethodPost, wsPath(m.ws, fmt.Sprintf("integration-approvals/%d/approve", a.approval)), map[string]any{"integration_id": m.in.ID}), http.StatusOK)
}

func (m *mailRig) publish(a *mailApp) {
	m.t.Helper()
	rec := m.owner.do(http.MethodPost, a.path+"/publish", map[string]any{"version": a.version, "acknowledge": []any{}})
	expect(m.t, rec, http.StatusOK)
	a.version = decode[apps.App](m.t, rec).Version
}

func (m *mailRig) open(ctx context.Context, c Credentials) (mailboxPoll, error) {
	return m.client.openPoll(ctx, m.host, m.port, c.Settings["username"], c.Extra["password"].Reveal(), c.Settings["folder"])
}

func (m *mailRig) poll() {
	m.t.Helper()
	if err := m.svc.pollMailboxWith(m.t.Context(), m.ws, m.in.ID, m.open); err != nil {
		m.t.Fatal(err)
	}
	m.svc.drainMessages(m.t.Context())
}

func (m *mailRig) subjects(a *mailApp) []string {
	m.t.Helper()
	rows, err := m.db.Query(`SELECT json_extract(data, '$.subject') FROM records
		WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') ORDER BY 1`, a.id)
	if err != nil {
		m.t.Fatal(err)
	}
	defer rows.Close()
	got := []string{}
	for rows.Next() {
		var subject string
		if err := rows.Scan(&subject); err != nil {
			m.t.Fatal(err)
		}
		got = append(got, subject)
	}
	if err := rows.Err(); err != nil {
		m.t.Fatal(err)
	}
	return got
}

func (m *mailRig) holds(a *mailApp, want ...string) {
	m.t.Helper()
	slices.Sort(want)
	if got := m.subjects(a); !slices.Equal(got, want) {
		m.t.Fatalf("records %q, want %q", got, want)
	}
}

func TestMailBetweenTheApprovalAndTheFirstPollBecomesARecord(t *testing.T) {
	m := newMailRig(t)
	app := m.draft("Inbox")
	m.arrive("INBOX", "before", time.Now().Add(-time.Minute))
	m.approve(app)
	m.publish(app)
	m.arrive("INBOX", "after", time.Now())
	m.poll()
	m.holds(app, "after")
	m.arrive("INBOX", "later", time.Now())
	m.poll()
	m.poll()
	m.holds(app, "after", "later")
}

func (m *mailRig) revoke(a *mailApp) {
	m.t.Helper()
	expect(m.t, m.owner.do(http.MethodPost, wsPath(m.ws, fmt.Sprintf("integration-approvals/%d/revoke", a.approval)), map[string]any{}), http.StatusOK)
}

func (m *mailRig) approvedAt(a *mailApp, at time.Time) {
	m.t.Helper()
	if _, err := m.db.Exec(`UPDATE app_integration_approvals SET decided_at = ? WHERE id = ?`, m.store.stamp(at), a.approval); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mailRig) set(change map[string]any) {
	m.t.Helper()
	expect(m.t, m.owner.do(http.MethodPatch, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.in.ID)), change), http.StatusOK)
}

func (m *mailRig) live(name string, approved time.Time) *mailApp {
	m.t.Helper()
	app := m.draft(name)
	m.approve(app)
	m.publish(app)
	m.approvedAt(app, approved)
	return app
}

func (m *mailRig) change(a *mailApp, field, set string) {
	m.t.Helper()
	rec := m.owner.do(http.MethodPatch, a.path, map[string]any{"definition": mailDefinition(m.t, field, set), "version": a.version})
	expect(m.t, rec, http.StatusOK)
	a.version = decode[apps.App](m.t, rec).Version
	a.slot = "inbox"
}

func ago(d time.Duration) time.Time { return time.Now().Add(-d) }

func TestMailIsReadFromTheApprovalHoweverLateTheFirstPollIs(t *testing.T) {
	m := newMailRig(t)
	m.arrive("INBOX", "last week", ago(7*24*time.Hour))
	m.arrive("INBOX", "a minute before", ago(3*time.Hour+time.Minute))
	app := m.live("Inbox", ago(3*time.Hour))
	m.arrive("INBOX", "a minute after", ago(3*time.Hour-time.Minute))
	down := errors.New("the mail server is down")
	state := map[int64]messagePollState{}
	m.svc.messagePollPass(m.t.Context(), state, func(ctx context.Context, workspace, id int64) error {
		return m.svc.pollMailboxWith(ctx, workspace, id, func(context.Context, Credentials) (mailboxPoll, error) { return nil, down })
	})
	if state[m.in.ID].failures != 1 {
		t.Fatalf("state %+v", state[m.in.ID])
	}
	m.arrive("INBOX", "while it was down", ago(time.Hour))
	m.poll()
	m.holds(app, "a minute after", "while it was down")
}

func TestMoreMailThanOnePollReadsKeepsTheStart(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	want := []string{}
	for i := range maxIMAPPollMessages + 5 {
		m.arrive("INBOX", fmt.Sprintf("old %02d", i), ago(2*time.Hour))
		subject := fmt.Sprintf("new %02d", i)
		m.arrive("INBOX", subject, ago(30*time.Minute))
		want = append(want, subject)
	}
	m.poll()
	m.holds(app, want[:maxIMAPPollMessages]...)
	m.poll()
	m.holds(app, want...)
}

func TestAMessageMovedInAfterTheFirstPollIsReadWhateverItsDate(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	m.poll()
	m.arrive("INBOX", "moved in", ago(30*24*time.Hour))
	m.poll()
	m.holds(app, "moved in")
}

func TestASecondAppNeitherResetsNorSkipsMail(t *testing.T) {
	m := newMailRig(t)
	m.arrive("INBOX", "old", ago(5*time.Hour))
	first := m.live("First", ago(4*time.Hour))
	m.arrive("INBOX", "one", ago(3*time.Hour))
	m.poll()
	m.arrive("INBOX", "two", ago(90*time.Minute))
	second := m.live("Second", ago(time.Hour))
	m.arrive("INBOX", "three", ago(30*time.Minute))
	m.poll()
	m.holds(first, "one", "two", "three")
	if got := m.subjects(second); !slices.Contains(got, "three") || slices.Contains(got, "one") || slices.Contains(got, "old") {
		t.Fatalf("the second app holds %q", got)
	}
}

func TestARevokedApprovalGivenAgainStartsAtTheNewOne(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(4*time.Hour))
	m.arrive("INBOX", "first time", ago(3*time.Hour))
	m.poll()
	m.revoke(app)
	m.arrive("INBOX", "while revoked", ago(2*time.Hour))
	m.approve(app)
	m.approvedAt(app, ago(time.Hour))
	m.arrive("INBOX", "second time", ago(30*time.Minute))
	m.poll()
	m.holds(app, "first time", "second time")
}

func TestANewContractKeepsTheMailOfTheOldOne(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(4*time.Hour))
	m.poll()
	m.arrive("INBOX", "between", ago(2*time.Hour))
	m.change(app, `,{"name":"body","type":"string"}`, `,"body":{"from":"body"}`)
	m.approve(app)
	m.publish(app)
	m.approvedAt(app, ago(time.Hour))
	m.poll()
	m.holds(app, "between")
}

func TestARevokedNewContractEndsTheOldApprovalsStart(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(6*time.Hour))
	m.poll()
	m.change(app, `,{"name":"body","type":"string"}`, `,"body":{"from":"body"}`)
	m.approve(app)
	m.publish(app)
	m.revoke(app)
	m.approvedAt(app, ago(4*time.Hour))
	m.arrive("INBOX", "while revoked", ago(2*time.Hour))
	m.approve(app)
	m.approvedAt(app, ago(time.Hour))
	m.arrive("INBOX", "again", ago(30*time.Minute))
	m.poll()
	m.holds(app, "again")
}

func TestMailThatCameWhileTheMailboxWasOffIsReadOnceItIsOn(t *testing.T) {
	for _, polled := range []bool{true, false} {
		m := newMailRig(t)
		m.arrive("INBOX", "old", ago(5*time.Hour))
		app := m.live("Inbox", ago(4*time.Hour))
		if polled {
			m.poll()
		}
		m.set(map[string]any{"disabled": true})
		m.arrive("INBOX", "while off", ago(time.Hour))
		m.set(map[string]any{"disabled": false})
		m.poll()
		m.holds(app, "while off")
	}
}

func TestAChangedMailboxStartsAtTheChangeNotAtTheOldApproval(t *testing.T) {
	m := newMailRig(t)
	m.folder("Support")
	app := m.live("Inbox", ago(4*time.Hour))
	m.arrive("Support", "before the change", ago(time.Hour))
	m.poll()
	m.set(map[string]any{"settings": mailSettings("Support")})
	m.arrive("Support", "after the change", time.Now())
	m.poll()
	m.holds(app, "after the change")
}

func (m *mailRig) resetUIDs() {
	m.t.Helper()
	if _, err := m.db.Exec(`UPDATE integration_cursors SET uidvalidity = 999999, next_uid = 50 WHERE integration_id = ?`, m.in.ID); err != nil {
		m.t.Fatal(err)
	}
}

func TestAResetAfterThreeDaysReadsMailFromTwoDaysAgo(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(-7*24*time.Hour))
	m.poll()
	m.arrive("INBOX", "while offline", clock.forward(24*time.Hour))
	clock.forward(48 * time.Hour)
	m.resetUIDs()
	m.poll()
	m.holds(app, "while offline")
}

func TestAResetBeforeTheFirstFullPollAfterUpgradeUsesTheApprovedStart(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(-7*24*time.Hour))
	m.poll()
	m.arrive("INBOX", "before approval", clock.at.Add(-8*24*time.Hour))
	m.arrive("INBOX", "waiting", clock.at.Add(-3*24*time.Hour))
	if _, err := m.db.Exec(`UPDATE integration_cursors SET last_full_poll_at = NULL, rescan_since = ?, caught_up_approval = NULL WHERE integration_id = ?`,
		clock.at.Add(-24*time.Hour).Format(time.DateOnly), m.in.ID); err != nil {
		t.Fatal(err)
	}
	m.resetUIDs()
	m.poll()
	m.holds(app, "waiting")
}

func TestAResetReadsOnlyFromTheDayBeforeTheLastFullPoll(t *testing.T) {
	for name, gap := range map[string]time.Duration{
		"recent poll":    time.Minute,
		"clock set back": -72 * time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			m := newMailRig(t)
			clock := m.clock()
			app := m.live("Inbox", clock.at.Add(-10*24*time.Hour))
			m.poll()
			clock.forward(5 * 24 * time.Hour)
			m.poll()
			clock.forward(gap)
			m.arrive("INBOX", "two days ago", clock.at.Add(-48*time.Hour))
			m.arrive("INBOX", "yesterday", clock.at.Add(-24*time.Hour))
			m.resetUIDs()
			m.poll()
			m.holds(app, "yesterday")
		})
	}
}

func TestAResetDuringCatchUpKeepsTheBacklogAndDeduplicatesMessageIDs(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(-7*24*time.Hour))
	m.arrive("INBOX", "already read", clock.at.Add(-time.Hour))
	m.poll()
	m.holds(app, "already read")
	clock.forward(24 * time.Hour)
	want := []string{"already read"}
	for i := range maxIMAPPollMessages + 1 {
		subject := fmt.Sprintf("waiting %02d", i)
		m.arrive("INBOX", subject, clock.at)
		want = append(want, subject)
	}
	clock.forward(48 * time.Hour)
	m.poll()
	m.holds(app, want[:maxIMAPPollMessages+1]...)
	for range 2 {
		m.resetUIDs()
		m.poll()
		m.holds(app, want[:maxIMAPPollMessages+1]...)
	}
	m.poll()
	m.holds(app, want...)
}

func TestAUIDValidityChangeNeverReachesBeforeTheApproval(t *testing.T) {
	m := newMailRig(t)
	m.arrive("INBOX", "before", ago(2*time.Hour))
	app := m.live("Inbox", ago(time.Hour))
	m.arrive("INBOX", "after", ago(30*time.Minute))
	m.poll()
	m.resetUIDs()
	m.arrive("INBOX", "during", ago(time.Minute))
	m.poll()
	m.holds(app, "after", "during")
}

func TestPollsAtOnceMakeOneRecord(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	m.arrive("INBOX", "once", ago(time.Minute))
	var ready, wg sync.WaitGroup
	ready.Add(4)
	results := make([]error, 4)
	for i := range results {
		wg.Go(func() {
			results[i] = m.svc.pollMailboxWith(m.t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
				box, err := m.open(ctx, c)
				ready.Done()
				ready.Wait()
				return box, err
			})
		})
	}
	wg.Wait()
	saved := 0
	for _, err := range results {
		switch {
		case err == nil:
			saved++
		case !errors.Is(err, errCursorStale):
			t.Fatal(err)
		}
	}
	if saved != 1 {
		t.Fatalf("%d polls saved the cursor", saved)
	}
	m.svc.drainMessages(m.t.Context())
	m.poll()
	m.holds(app, "once")
}

func TestAnApprovalReplacedDuringAPollLeavesTheMailForTheNextOne(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(2*time.Hour))
	m.arrive("INBOX", "before the new approval", ago(90*time.Minute))
	err := m.svc.pollMailboxWith(m.t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		m.revoke(app)
		m.approve(app)
		m.approvedAt(app, ago(time.Hour))
		return m.open(ctx, c)
	})
	if !errors.Is(err, errMessageTargetLost) {
		t.Fatalf("poll across two approvals: %v", err)
	}
	m.arrive("INBOX", "after it", ago(time.Minute))
	m.poll()
	m.holds(app, "after it")
}

func TestAMailboxIsPolledAsSoonAsItHasAnApprovedApp(t *testing.T) {
	m := newMailRig(t)
	now := time.Now()
	m.svc.now = func() time.Time { return now }
	state := map[int64]messagePollState{}
	opens := 0
	pass := func() {
		m.svc.messagePollPass(m.t.Context(), state, func(ctx context.Context, workspace, id int64) error {
			return m.svc.pollMailboxWith(ctx, workspace, id, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
				opens++
				return m.open(ctx, c)
			})
		})
		now = now.Add(messagePollTick)
	}
	pass()
	pass()
	if opens != 0 {
		t.Fatalf("a mailbox with no approved app was opened %d times", opens)
	}
	m.live("Inbox", now)
	pass()
	if opens != 1 {
		t.Fatalf("opened %d times on the pass after the approval", opens)
	}
	pass()
	if opens != 1 {
		t.Fatal("a polled mailbox was opened again before its two minutes")
	}
}

func TestASearchByDateIsBounded(t *testing.T) {
	m := newMailRig(t)
	for range imapUIDWindow + 3 {
		m.arrive("INBOX", "bulk", ago(time.Hour))
	}
	box, err := m.client.openPoll(t.Context(), m.host, m.port, "user@example.com", "password", "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	defer box.close()
	found, err := box.discover(1, ago(48*time.Hour))
	if err != nil || len(found.UIDs) != imapUIDWindow || found.Next != imapUIDWindow+1 {
		t.Fatalf("first: %d UIDs, next %d, %v", len(found.UIDs), found.Next, err)
	}
	arrived, err := box.arrivals(found.UIDs)
	if err != nil || len(arrived) != imapUIDWindow {
		t.Fatalf("%d arrivals: %v", len(arrived), err)
	}
	found, err = box.discover(found.Next, ago(48*time.Hour))
	if err != nil || len(found.UIDs) != 3 || found.Next != imapUIDWindow+4 {
		t.Fatalf("second: %d UIDs, next %d, %v", len(found.UIDs), found.Next, err)
	}
}
