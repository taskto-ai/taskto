package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/integrations/testprovider"
)

const testMessagesProvider = "messages_test"

var (
	messagesHookSecret = "msgs-" + strings.Repeat("Fake", 6)
	mailboxPassword    = "mbox-" + strings.Repeat("Pass", 6)
)

type messagesTestProvider struct{}

func (messagesTestProvider) ID() string              { return testMessagesProvider }
func (messagesTestProvider) Kinds() []string         { return []string{KindMessages} }
func (messagesTestProvider) APIVersion() string      { return "" }
func (messagesTestProvider) Settings() []SettingSpec { return []SettingSpec{} }
func (messagesTestProvider) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretWebhookSecret, Required: true}, {Name: "mailbox_password"}}
}

func (messagesTestProvider) CheckSecret(name, value string) error {
	if len(value) >= 16 && printable(value) {
		return nil
	}
	return invalidSecret(name)
}

func (messagesTestProvider) Mode(map[string]string, string) string { return ModeLive }

func (messagesTestProvider) Hosts(map[string]string) []string { return []string{"messages.test"} }

func (messagesTestProvider) VerifyWebhook(h http.Header, body []byte, secrets WebhookSecrets, _ time.Time) error {
	sig := h.Get(testprovider.MessagesSignatureHeader)
	for _, s := range []Secret{secrets.Current, secrets.Previous} {
		if s != "" && testprovider.VerifyMessages(s.Reveal(), sig, body) {
			return nil
		}
	}
	return errBadSignature
}

func (messagesTestProvider) NormalizeMessages(body []byte) ([]inbound.Message, bool) {
	return testprovider.ParseMessages(body)
}

func messagesBody(name string) map[string]any { return messagesBodyWith(name, messagesHookSecret) }

func messagesBodyWith(name, hook string) map[string]any {
	return map[string]any{
		"provider": testMessagesProvider, "name": name, "display_name": "Inbox " + name,
		"secrets": map[string]string{SecretWebhookSecret: hook, "mailbox_password": mailboxPassword},
	}
}

var otherHookSecret = "msgs-" + strings.Repeat("Rota", 6)

type fakeWriter struct {
	db     *sql.DB
	mu     sync.Mutex
	calls  []inbound.Write
	before func(w inbound.Write)
	fail   func(w inbound.Write) error
	after  func(w inbound.Write)
}

func (f *fakeWriter) WriteMessage(ctx context.Context, w inbound.Write) (inbound.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, w)
	before, fail, after := f.before, f.fail, f.after
	f.mu.Unlock()
	if before != nil {
		before(w)
	}
	if fail != nil {
		if err := fail(w); err != nil {
			return inbound.Result{}, err
		}
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return inbound.Result{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO written_messages (message_id, app_id, body) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		w.MessageID, w.AppID, w.Message.Body); err != nil {
		return inbound.Result{}, err
	}
	res := inbound.Result{Written: true}
	if w.Done != nil {
		if err := w.Done(ctx, tx, res); err != nil {
			return inbound.Result{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return inbound.Result{}, err
	}
	if after != nil {
		after(w)
	}
	return res, nil
}

func (f *fakeWriter) called() []inbound.Write {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]inbound.Write(nil), f.calls...)
}

type fakeTargets struct {
	mu    sync.Mutex
	apps  []inbound.Target
	asked [][2]int64
}

func (f *fakeTargets) MessageTargets(_ context.Context, workspace, integration int64) ([]inbound.Target, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, [2]int64{workspace, integration})
	return f.apps, nil
}

type msgRig struct {
	*env
	clock   *testprovider.ManualClock
	owner   *client
	ws      int64
	in      Integration
	send    *testprovider.MessageSender
	writer  *fakeWriter
	targets *fakeTargets
}

func newMsgRig(t *testing.T) *msgRig {
	t.Helper()
	useProviders(t, messagesTestProvider{})
	clock := testprovider.NewManualClock(time.Time{})
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Now: clock.Now})
	if _, err := e.db.Exec(`CREATE TABLE written_messages (message_id INTEGER, app_id INTEGER, body TEXT, PRIMARY KEY (message_id, app_id))`); err != nil {
		t.Fatal(err)
	}
	owner, ws := e.setup()
	r := &msgRig{env: e, clock: clock, owner: owner, ws: ws}
	r.in = e.create(owner, ws, messagesBody("inbox"))
	r.send = r.senderFor(r.in, messagesHookSecret)
	r.writer = &fakeWriter{db: e.db}
	r.targets = &fakeTargets{apps: []inbound.Target{{AppID: 1, Slot: "inbox"}}}
	e.svc.UseMessages(r.writer, r.targets)
	return r
}

func (r *msgRig) senderFor(in Integration, secret string) *testprovider.MessageSender {
	if in.WebhookURL == nil {
		r.t.Fatal("the integration has no webhook address")
	}
	return testprovider.NewMessageSender(r.h, HookPrefix+strings.TrimPrefix(*in.WebhookURL, hookOrigin+HookPrefix), secret)
}

func (r *msgRig) msg(id string) testprovider.Message {
	return testprovider.NewMessage(id, r.clock.Now())
}

func (r *msgRig) deliver(ids ...string) {
	r.t.Helper()
	msgs := make([]testprovider.Message, len(ids))
	for i, id := range ids {
		msgs[i] = r.msg(id)
	}
	expect(r.t, r.send.Send(msgs...), http.StatusOK)
}

func (r *msgRig) run() bool {
	r.t.Helper()
	ok, err := r.svc.runMessage(context.Background(), r.svc.messages.Load())
	if err != nil {
		r.t.Fatal(err)
	}
	return ok
}

func (r *msgRig) drain() {
	r.t.Helper()
	for r.run() {
	}
}

type msgRow struct {
	ID       string
	State    string
	Attempts int
	Lease    int64
	Code     string
	Text     string
	NextAt   string
}

func (r *msgRig) rows() []msgRow {
	r.t.Helper()
	rows, err := r.db.Query(`SELECT provider_message_id, state, attempts, lease, coalesce(error_code, ''),
		coalesce(from_address, '') || coalesce(from_name, '') || coalesce(subject, '') || coalesce(body, ''), next_attempt_at
		FROM integration_messages ORDER BY id`)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []msgRow
	for rows.Next() {
		var m msgRow
		if err := rows.Scan(&m.ID, &m.State, &m.Attempts, &m.Lease, &m.Code, &m.Text, &m.NextAt); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func (r *msgRig) only() msgRow {
	r.t.Helper()
	rows := r.rows()
	if len(rows) != 1 {
		r.t.Fatalf("rows = %+v", rows)
	}
	return rows[0]
}

func (r *msgRig) written() int {
	r.t.Helper()
	var n int
	if err := r.db.QueryRow(`SELECT count(*) FROM written_messages`).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func TestAVerifiedDeliveryIsStoredOnceAndAReplayAddsNoRow(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	m := r.only()
	if m.ID != "m-1" || m.State != "pending" || m.Text != "customer@example.testA CustomerHelloIs anyone there?" {
		t.Fatalf("stored = %+v", m)
	}
	r.deliver("m-1")
	r.deliver("m-1", "m-2")
	if rows := r.rows(); len(rows) != 2 || rows[0].ID != "m-1" || rows[1].ID != "m-2" {
		t.Fatalf("after a replay = %+v", rows)
	}
}

func TestEveryRefusalOfAMessagesDeliveryIsTheSame404AndStoresNothing(t *testing.T) {
	r := newMsgRig(t)
	body := testprovider.MessagesBody(r.msg("m-1"))
	sig := testprovider.SignMessages(messagesHookSecret, body)
	other := testprovider.MessagesBody(r.msg("m-2"))
	disabled := r.create(r.owner, r.ws, messagesBodyWith("off", otherHookSecret))
	off := r.senderFor(disabled, otherHookSecret)
	expect(t, r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", disabled.ID)), map[string]any{"disabled": true}), http.StatusOK)
	unknown := testprovider.NewMessageSender(r.h, HookPrefix+token(), messagesHookSecret)

	replies := map[string]string{}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"unsigned":      r.send.SendRaw(body, ""),
		"wrong key":     r.send.SendRaw(body, testprovider.SignMessages("another-"+messagesHookSecret, body)),
		"altered body":  r.send.SendRaw(other, sig),
		"unknown id":    unknown.Send(r.msg("m-1")),
		"disabled":      off.Send(r.msg("m-1")),
		"not hex":       r.send.SendRaw(body, "zz"),
		"empty content": r.send.SendRaw(nil, sig),
	} {
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, rec.Code)
		}
		replies[rec.Body.String()] = name
	}
	if len(replies) != 1 {
		t.Fatalf("the refusals differ: %v", replies)
	}
	if rows := r.rows(); len(rows) != 0 {
		t.Fatalf("a refused delivery stored %+v", rows)
	}
}

func TestADeliveryVerifiedBeforeTheIntegrationWasDisabledStoresNothing(t *testing.T) {
	r := newMsgRig(t)
	r.svc.afterLookup = func() {
		if _, err := r.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, r.store.stamp(r.clock.Now()), r.in.ID); err != nil {
			t.Error(err)
		}
	}
	expect(t, r.send.Send(r.msg("m-1")), http.StatusNotFound)
	if rows := r.rows(); len(rows) != 0 {
		t.Fatalf("stored %+v", rows)
	}
}

func TestOnlyValidMessagesOfADeliveryAreStoredAndTooManyAreRefused(t *testing.T) {
	r := newMsgRig(t)
	long, wrongChannel := r.msg("long"), r.msg("sms")
	long.Body = strings.Repeat("x", inbound.MaxBody+1)
	wrongChannel.Channel = "sms"
	expect(t, r.send.Send(long, wrongChannel, r.msg("fine")), http.StatusOK)
	if m := r.only(); m.ID != "fine" {
		t.Fatalf("stored %+v", m)
	}
	expect(t, r.send.Send(long, wrongChannel), http.StatusOK)
	if rows := r.rows(); len(rows) != 1 {
		t.Fatalf("a delivery of invalid messages stored %+v", rows)
	}
	many := make([]testprovider.Message, maxMessagesPerDelivery+1)
	for i := range many {
		many[i] = r.msg(fmt.Sprintf("bulk-%d", i))
	}
	expectCode(t, r.send.Send(many...), http.StatusRequestEntityTooLarge, string(apierr.CodeWebhookTooLarge))
	if rows := r.rows(); len(rows) != 1 {
		t.Fatalf("a delivery of too many stored %+v", rows)
	}
}

func TestTheTextOfAMessageIsGoneOnceItEnds(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("applied")
	r.drain()
	r.targets.apps = nil
	r.deliver("ignored")
	r.drain()
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "inbox"}}
	r.writer.fail = func(inbound.Write) error { return errors.New("the app is unavailable") }
	r.deliver("failing")
	for range maxEventAttempts {
		r.drain()
		r.clock.Advance(time.Hour)
	}
	want := map[string]string{"applied": "applied", "ignored": "ignored", "failing": "failed"}
	rows := r.rows()
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for _, m := range rows {
		if m.State != want[m.ID] || m.Text != "" {
			t.Errorf("%s = %+v", m.ID, m)
		}
	}
}

func TestTheSchemaRefusesAFinishedMessageThatKeepsItsText(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	for _, state := range []string{"applied", "ignored", "failed"} {
		if _, err := r.db.Exec(`UPDATE integration_messages SET state = ?`, state); err == nil {
			t.Errorf("a %s message kept its text", state)
		}
	}
	if _, err := r.db.Exec(`UPDATE integration_messages SET state = 'running'`); err != nil {
		t.Fatalf("a running message needs its text: %v", err)
	}
}

func TestAMessageIsClaimedByOneWorkerAtATime(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, found, err := r.svc.claimMessage(context.Background())
			if err != nil {
				t.Error(err)
			}
			if found {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d workers claimed one message", won)
	}
}

func TestALeaseThatRanOutGivesTheMessageToTheNextTryAndTheStaleOneSettlesNothing(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	ctx := context.Background()
	first, found, err := r.svc.claimMessage(ctx)
	if err != nil || !found || first.lease != 1 {
		t.Fatalf("first claim = %+v, %v, %v", first, found, err)
	}
	r.clock.Advance(eventLease + time.Second)
	second, found, err := r.svc.claimMessage(ctx)
	if err != nil || !found || second.id != first.id || second.lease != 2 || second.attempts != 2 {
		t.Fatalf("second claim = %+v, %v, %v", second, found, err)
	}
	if err := r.svc.finishMessage(ctx, first, EventApplied, "", r.store.stamp(r.clock.Now())); err != nil {
		t.Fatal(err)
	}
	if m := r.only(); m.State != "running" || m.Lease != 2 {
		t.Fatalf("a stale try settled the message: %+v", m)
	}
	if err := r.svc.finishMessage(ctx, second, EventApplied, "", r.store.stamp(r.clock.Now())); err != nil {
		t.Fatal(err)
	}
	if m := r.only(); m.State != "applied" {
		t.Fatalf("the current try couldn't settle: %+v", m)
	}
}

func TestFiveFailedTriesEndAMessageFailedWithBackoffBetween(t *testing.T) {
	r := newMsgRig(t)
	r.writer.fail = func(inbound.Write) error { return errors.New("the app is unavailable") }
	r.deliver("m-1")
	var waits []time.Duration
	for try := 1; try <= maxEventAttempts; try++ {
		if !r.run() {
			t.Fatalf("try %d found nothing", try)
		}
		m := r.only()
		if try < maxEventAttempts {
			next, err := time.Parse(timeFormat, m.NextAt)
			if err != nil || m.State != "pending" || m.Attempts != try {
				t.Fatalf("after try %d = %+v, %v", try, m, err)
			}
			waits = append(waits, next.Sub(r.clock.Now()))
			if r.run() {
				t.Fatalf("a message was retried before its backoff ended")
			}
			r.clock.Advance(waits[len(waits)-1])
		}
	}
	if m := r.only(); m.State != "failed" || m.Attempts != maxEventAttempts || m.Code != string(apierr.CodeIntegrationEventGaveUp) {
		t.Fatalf("after five tries = %+v", m)
	}
	if want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}; fmt.Sprint(waits) != fmt.Sprint(want) {
		t.Fatalf("backoff = %v, want %v", waits, want)
	}
	if r.run() {
		t.Fatal("a failed message was taken again")
	}
}

func TestTheWriteAndTheSettlingAreOneTransactionUnderTheLease(t *testing.T) {
	t.Run("a lease that was taken over rolls the write back", func(t *testing.T) {
		r := newMsgRig(t)
		r.deliver("m-1")
		r.writer.before = func(inbound.Write) {
			if _, err := r.db.Exec(`UPDATE integration_messages SET lease = lease + 1`); err != nil {
				t.Error(err)
			}
		}
		r.run()
		if n := r.written(); n != 0 {
			t.Fatalf("a stale try wrote %d records", n)
		}
		if m := r.only(); m.State == "applied" {
			t.Fatalf("a stale try settled: %+v", m)
		}
	})
	t.Run("an integration removed meanwhile rolls the write back", func(t *testing.T) {
		r := newMsgRig(t)
		r.deliver("m-1")
		r.writer.before = func(inbound.Write) {
			expect(t, r.owner.do(http.MethodDelete, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), nil), http.StatusNoContent)
		}
		r.run()
		if n := r.written(); n != 0 {
			t.Fatalf("a removed integration's message wrote %d records", n)
		}
	})
	t.Run("a write that settles commits both", func(t *testing.T) {
		r := newMsgRig(t)
		r.deliver("m-1")
		r.drain()
		if m := r.only(); m.State != "applied" || r.written() != 1 {
			t.Fatalf("applied = %+v, written %d", m, r.written())
		}
	})
}

func TestEveryTargetGetsTheMessageAndOnlyTheLastSettlesIt(t *testing.T) {
	r := newMsgRig(t)
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "a"}, {AppID: 2, Slot: "b"}, {AppID: 3, Slot: "c"}}
	r.deliver("m-1")
	r.drain()
	calls := r.writer.called()
	if len(calls) != 3 {
		t.Fatalf("calls = %d", len(calls))
	}
	for i, c := range calls {
		if c.WorkspaceID != r.ws || c.IntegrationID != r.in.ID || c.MessageID == 0 || c.Message.ProviderID != "m-1" || c.Done == nil {
			t.Errorf("call %d = %+v", i, c)
		}
	}
	if m := r.only(); m.State != "applied" || r.written() != 3 {
		t.Fatalf("after = %+v, written %d", m, r.written())
	}
}

func TestARetryAfterTheLastTargetFailedWritesTheEarlierOnesOnce(t *testing.T) {
	r := newMsgRig(t)
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "a"}, {AppID: 2, Slot: "b"}}
	failed := false
	r.writer.fail = func(w inbound.Write) error {
		if w.AppID == 2 && !failed {
			failed = true
			return errors.New("lost the answer")
		}
		return nil
	}
	r.deliver("m-1")
	r.drain()
	r.clock.Advance(time.Minute)
	r.drain()
	if m := r.only(); m.State != "applied" || r.written() != 2 {
		t.Fatalf("after the retry = %+v, written %d", m, r.written())
	}
}

func TestAMessageWithNoAppOrARefusalEndsIgnoredWithItsCode(t *testing.T) {
	r := newMsgRig(t)
	r.targets.apps = nil
	r.deliver("none")
	r.drain()
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "a"}}
	r.writer.fail = func(inbound.Write) error { return inbound.ErrRefused }
	r.deliver("refused")
	r.drain()
	r.writer.fail = func(w inbound.Write) error {
		if w.AppID == 1 {
			return inbound.ErrRefused
		}
		return nil
	}
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "a"}, {AppID: 2, Slot: "b"}}
	r.deliver("one-refuses")
	r.drain()
	got := map[string]string{}
	for _, m := range r.rows() {
		got[m.ID] = m.State + " " + m.Code
	}
	want := map[string]string{
		"none":        "ignored " + string(apierr.CodeIntegrationMessageNoApp),
		"refused":     "ignored " + string(apierr.CodeIntegrationMessageRefused),
		"one-refuses": "applied ",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAFullTargetDoesNotStopTheOtherApps(t *testing.T) {
	r := newMsgRig(t)
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "a"}, {AppID: 2, Slot: "b"}, {AppID: 3, Slot: "c"}}
	r.writer.fail = func(w inbound.Write) error {
		if w.AppID == 2 {
			return &inbound.Terminal{Code: string(apierr.CodeIntegrationMessageAppFull)}
		}
		return nil
	}
	r.deliver("full-middle")
	r.drain()
	calls := r.writer.called()
	if len(calls) != 3 {
		t.Fatalf("calls = %d", len(calls))
	}
	if m := r.only(); m.State != "failed" || m.Code != string(apierr.CodeIntegrationMessageAppFull) || m.Attempts != 1 || r.written() != 2 {
		t.Fatalf("after = %+v, written %d", m, r.written())
	}
}

func TestAFullAppEndsTheMessageFailedWithoutAnotherTry(t *testing.T) {
	r := newMsgRig(t)
	r.writer.fail = func(inbound.Write) error {
		return &inbound.Terminal{Code: string(apierr.CodeIntegrationMessageAppFull)}
	}
	r.deliver("full")
	r.drain()
	if m := r.only(); m.State != "failed" || m.Code != string(apierr.CodeIntegrationMessageAppFull) || m.Attempts != 1 {
		t.Fatalf("message = %+v", m)
	}
}

func TestADisabledIntegrationsMessagePastTheRetentionWindowIsCleared(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("old")
	r.clock.Advance(keepEventsAll - time.Hour)
	r.deliver("fresh")
	expect(t, r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), map[string]any{"disabled": true}), http.StatusOK)
	r.clock.Advance(2 * time.Hour)
	if err := r.svc.purgeMessages(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := map[string]msgRow{}
	for _, m := range r.rows() {
		got[m.ID] = m
	}
	if old, ok := got["old"]; ok {
		t.Fatalf("a disabled integration's message past the window was kept: %+v", old)
	}
	fresh, ok := got["fresh"]
	if !ok || fresh.State != "pending" || fresh.Text == "" {
		t.Fatalf("a message inside the window = %+v, present %v", fresh, ok)
	}
	if r.run() {
		t.Fatal("a disabled integration's message inside the window was taken")
	}
}

func TestADisabledIntegrationsMessagesWaitUntilItIsEnabled(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	one := wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID))
	expect(t, r.owner.do(http.MethodPatch, one, map[string]any{"disabled": true}), http.StatusOK)
	if r.run() {
		t.Fatal("a disabled integration's message was taken")
	}
	if m := r.only(); m.State != "pending" || m.Text == "" {
		t.Fatalf("waiting = %+v", m)
	}
	expect(t, r.owner.do(http.MethodPatch, one, map[string]any{"disabled": false}), http.StatusOK)
	r.drain()
	if m := r.only(); m.State != "applied" {
		t.Fatalf("after enabling = %+v", m)
	}
}

func TestAMessageIsOfferedOnlyToTheAppsOfItsOwnWorkspace(t *testing.T) {
	r := newMsgRig(t)
	_, other := r.otherWorkspace(r.owner)
	second := r.create(r.owner, other, messagesBodyWith("inbox", otherHookSecret))
	r.deliver("in-a")
	expect(t, r.senderFor(second, otherHookSecret).Send(r.msg("in-b")), http.StatusOK)
	r.drain()
	r.targets.mu.Lock()
	defer r.targets.mu.Unlock()
	want := [][2]int64{{r.ws, r.in.ID}, {other, second.ID}}
	if fmt.Sprint(r.targets.asked) != fmt.Sprint(want) {
		t.Fatalf("targets asked for %v, want %v", r.targets.asked, want)
	}
	for _, c := range r.writer.called() {
		if c.Message.ProviderID == "in-b" && (c.WorkspaceID != other || c.IntegrationID != second.ID) {
			t.Errorf("a message of workspace %d was offered as %+v", other, c)
		}
	}
}

func TestMessagesAreKeptAsLongAsEventsAreAndNoLonger(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("done", "failing", "also-failing")
	r.writer.fail = func(w inbound.Write) error {
		if w.Message.ProviderID != "done" {
			return errors.New("the app is unavailable")
		}
		return nil
	}
	for range maxEventAttempts {
		r.drain()
		r.clock.Advance(time.Hour)
	}
	r.clock.Set(testprovider.DefaultStart.Add(keepEventsDone + 24*time.Hour))
	if err := r.svc.purgeMessages(context.Background()); err != nil {
		t.Fatal(err)
	}
	ids := func() string {
		var out []string
		for _, m := range r.rows() {
			out = append(out, m.ID+":"+m.State)
		}
		return strings.Join(out, ",")
	}
	if got := ids(); got != "failing:failed,also-failing:failed" {
		t.Fatalf("after 31 days = %s", got)
	}
	r.clock.Set(testprovider.DefaultStart.Add(keepEventsAll + 24*time.Hour))
	if err := r.svc.purgeMessages(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := ids(); got != "" {
		t.Fatalf("after 91 days = %s", got)
	}
}

func TestALogLineOfTheMessagePathCarriesNoTextOfAMessage(t *testing.T) {
	r := newMsgRig(t)
	r.writer.fail = func(inbound.Write) error { return errors.New("the app is unavailable") }
	long := r.msg("m-1")
	long.Body = strings.Repeat("y", inbound.MaxBody+1)
	expect(t, r.send.Send(long, r.msg("m-2")), http.StatusOK)
	r.drain()
	logged := r.logs.String()
	if !strings.Contains(logged, "a message couldn't be handed to its apps") {
		t.Fatalf("the path logged nothing to check: %q", logged)
	}
	for _, text := range []string{"customer@example.test", "A Customer", "Hello", "Is anyone there?", strings.Repeat("y", 20), messagesHookSecret} {
		if strings.Contains(logged, text) {
			t.Errorf("the logs hold %q", text)
		}
	}
}

func TestAMessagesIntegrationIsCreatedAuditedAndHasNoLimits(t *testing.T) {
	r := newMsgRig(t)
	if r.in.Kind != KindMessages || r.in.Secrets[SecretWebhookSecret] != "set" || r.in.Secrets["mailbox_password"] != "set" {
		t.Fatalf("created = %+v", r.in)
	}
	rec := r.owner.do(http.MethodGet, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), nil)
	for _, absent := range []string{"max_amount_minor", "currencies"} {
		if _, there := keysOf(t, rec)[absent]; there {
			t.Errorf("the view has %s", absent)
		}
	}
	if ceiling, currencies := r.oauthLimits(r.in.ID); ceiling != noMoneyCeiling || currencies != `["`+noMoneyCurrency+`"]` {
		t.Fatalf("stored limits = %d %s", ceiling, currencies)
	}
	events := r.events(r.ws, audit.IntegrationCreated)
	if len(events) != 1 || events[0].Details["kind"] != KindMessages || events[0].Details["provider"] != testMessagesProvider ||
		events[0].Details["webhook_secret_set"] != true || events[0].Details["api_key_set"] != nil {
		t.Fatalf("audit = %+v", events)
	}
	expect(t, r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), map[string]any{"max_amount_minor": 5}), http.StatusBadRequest)
}

func TestAProvidersOwnSecretsReachTheCredentialsOnlyUnderTheNamesItDeclares(t *testing.T) {
	r := newMsgRig(t)
	ctx := context.Background()
	var publicID string
	if err := r.db.QueryRow(`SELECT public_id FROM integrations WHERE id = ?`, r.in.ID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	ref := sealRef{workspace: r.ws, id: r.in.ID, publicID: publicID}
	if err := r.store.tx(ctx, func(tx *sql.Tx) error {
		return r.store.seal(ctx, tx, ref, "stray_secret", "stray-"+mailboxPassword, nil)
	}); err != nil {
		t.Fatal(err)
	}
	creds, err := r.store.credentials(ctx, r.ws, r.in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Extra["mailbox_password"].Reveal() != mailboxPassword || len(creds.Extra) != 1 {
		t.Fatalf("extra = %v", creds.Extra)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", creds, creds, creds), mailboxPassword) {
		t.Fatal("the credentials print a secret")
	}
}

func TestAnEarlierTargetsRecordIsRolledBackWhenTheLeaseIsLostBeforeTheLastSettles(t *testing.T) {
	r := newMsgRig(t)
	r.targets.apps = []inbound.Target{{AppID: 1, Slot: "a"}, {AppID: 2, Slot: "b"}}
	r.writer.before = func(w inbound.Write) {
		if w.AppID != 1 {
			return
		}
		if _, err := r.db.Exec(`UPDATE integration_messages SET lease = lease + 1`); err != nil {
			t.Error(err)
		}
	}
	r.deliver("m-1")
	r.run()
	if n := r.written(); n != 0 {
		t.Fatalf("a try that lost its lease left %d records", n)
	}
	if m := r.only(); m.State == "applied" {
		t.Fatalf("a stale try settled: %+v", m)
	}
}

func TestADrainPassTakesAtMostABatchAndWakesTheWorkerForTheRest(t *testing.T) {
	r := newMsgRig(t)
	r.targets.apps = nil
	for first := 0; first < messageBatch+2; first += maxMessagesPerDelivery {
		ids := make([]string, 0, maxMessagesPerDelivery)
		for i := first; i < min(first+maxMessagesPerDelivery, messageBatch+2); i++ {
			ids = append(ids, fmt.Sprintf("bulk-%d", i))
		}
		r.deliver(ids...)
	}
	select {
	case <-r.svc.messageWake:
	default:
	}
	r.svc.drainMessages(context.Background())
	var ended int
	if err := r.db.QueryRow(`SELECT count(*) FROM integration_messages WHERE state = 'ignored'`).Scan(&ended); err != nil {
		t.Fatal(err)
	}
	if ended != messageBatch {
		t.Fatalf("one pass ended %d messages, want %d", ended, messageBatch)
	}
	select {
	case <-r.svc.messageWake:
	default:
		t.Fatal("a pass that stopped at its batch didn't wake the worker for the rest")
	}
}

func TestAnUpdatedProviderSecretIsSealedAndAuditedWithoutItsName(t *testing.T) {
	r := newMsgRig(t)
	fresh := "mbox-" + strings.Repeat("Rota", 6)
	rec := r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), map[string]any{"secrets": map[string]string{"mailbox_password": fresh}})
	expect(t, rec, http.StatusOK)
	creds, err := r.store.credentials(context.Background(), r.ws, r.in.ID)
	if err != nil || creds.Extra["mailbox_password"].Reveal() != fresh {
		t.Fatalf("the credential after the update = %v, %v", creds.Extra, err)
	}
	events := r.events(r.ws, audit.IntegrationUpdated)
	if len(events) != 1 || fmt.Sprint(events[0].Details["fields"]) != "[provider_secret]" {
		t.Fatalf("audit = %+v", events)
	}
	expectCode(t, r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), map[string]any{"secrets": map[string]string{"stray_secret": fresh}}), http.StatusBadRequest, string(apierr.CodeBadRequest))
}

func (r *msgRig) lease() (lease int64, until sql.NullString, state string) {
	r.t.Helper()
	if err := r.db.QueryRow(`SELECT lease, lease_until, state FROM integration_messages`).Scan(&lease, &until, &state); err != nil {
		r.t.Fatal(err)
	}
	return lease, until, state
}

func TestAMessageWhoseFifthTryDiedIsNeverOfferedASixthTime(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	ctx := context.Background()
	for try := 1; try <= maxEventAttempts; try++ {
		m, found, err := r.svc.claimMessage(ctx)
		if err != nil || !found || m.attempts != try {
			t.Fatalf("claim %d = %+v, %v, %v", try, m, found, err)
		}
		r.clock.Advance(eventLease + time.Second)
	}
	if m := r.only(); m.State != "running" || m.Attempts != maxEventAttempts {
		t.Fatalf("after five dead tries = %+v", m)
	}
	if r.run() {
		t.Fatal("a message with five tries was claimed again")
	}
	if calls := r.writer.called(); len(calls) != 0 {
		t.Fatalf("a sixth try offered the message to %d apps", len(calls))
	}
	if m := r.only(); m.State != "failed" || m.Attempts != maxEventAttempts || m.Code != string(apierr.CodeIntegrationEventGaveUp) || m.Text != "" {
		t.Fatalf("after the lease ran out on the fifth try = %+v", m)
	}
}

func TestAProcessThatDiesRightAfterTheWriteCommitsLeavesTheMessageSettled(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	ctx, die := context.WithCancel(context.Background())
	defer die()
	r.writer.after = func(inbound.Write) { die() }
	if ok, err := r.svc.runMessage(ctx, r.svc.messages.Load()); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted run = %v, %v", ok, err)
	}
	if n := r.written(); n != 1 {
		t.Fatalf("the committed write left %d records", n)
	}
	if m := r.only(); m.State != "applied" || m.Text != "" {
		t.Fatalf("a crash after the write left the message %+v", m)
	}
	r.clock.Advance(eventLease + time.Hour)
	if r.run() {
		t.Fatal("a written message was offered again after the crash")
	}
}

func TestAStaleTriesRequeueLeavesTheCurrentTriesRowAlone(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("m-1")
	ctx := context.Background()
	first, found, err := r.svc.claimMessage(ctx)
	if err != nil || !found {
		t.Fatalf("first claim = %+v, %v, %v", first, found, err)
	}
	r.clock.Advance(eventLease + time.Second)
	second, found, err := r.svc.claimMessage(ctx)
	if err != nil || !found || second.lease != 2 {
		t.Fatalf("second claim = %+v, %v, %v", second, found, err)
	}
	_, heldUntil, _ := r.lease()
	if !heldUntil.Valid {
		t.Fatal("the current try has no lease deadline")
	}
	if err := r.svc.settleMessage(ctx, first, false, errors.New("the app is unavailable")); err != nil {
		t.Fatal(err)
	}
	lease, until, state := r.lease()
	if state != "running" || lease != 2 || until != heldUntil {
		t.Fatalf("a stale try's requeue changed the current try's row: state %s, lease %d, until %v (was %v)", state, lease, until, heldUntil)
	}
	if m := r.only(); m.Code != "" || m.State != "running" {
		t.Fatalf("a stale try's requeue left %+v", m)
	}
	r.clock.Advance(time.Hour)
	if err := r.svc.finishMessage(ctx, second, EventApplied, "", r.store.stamp(r.clock.Now())); err != nil {
		t.Fatal(err)
	}
	if m := r.only(); m.State != "applied" {
		t.Fatalf("the current try couldn't settle: %+v", m)
	}
}

func TestTheRunningWorkerPurgesMessagesPastTheirRetention(t *testing.T) {
	r := newMsgRig(t)
	r.deliver("done")
	r.drain()
	if m := r.only(); m.State != "applied" {
		t.Fatalf("before = %+v", m)
	}
	r.clock.Set(testprovider.DefaultStart.Add(keepEventsDone + 24*time.Hour))
	tick := make(chan time.Time)
	r.svc.messageTidy = tick
	stop := r.svc.StartMessages(context.Background())
	defer stop()
	select {
	case tick <- r.clock.Now():
	case <-time.After(10 * time.Second):
		t.Fatal("the worker never listened for its tidy tick")
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(r.rows()) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the running worker didn't purge: %+v", r.rows())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
