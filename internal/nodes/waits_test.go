package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

type fakeSender struct {
	mu         sync.Mutex
	sent       map[string]int
	contents   map[string]string
	crashes    int
	err        error
	before     func()
	afterGuard func()
	target     *WakeTarget
	message    *string
	offline    error
	plain      map[string]bool
}

func (f *fakeSender) OfflineMessage(context.Context, int64, int64, int64, int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.offline != nil {
		return "", f.offline
	}
	if f.message != nil {
		return *f.message, nil
	}
	return "Plan the week", nil
}

func (f *fakeSender) SendForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, WakeTarget) error) error {
	return f.send(ctx, content, requestID, guard, false)
}

func (f *fakeSender) SendPlainForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, WakeTarget) error) error {
	return f.send(ctx, content, requestID, guard, true)
}

func (f *fakeSender) send(ctx context.Context, content, requestID string, guard func(context.Context, WakeTarget) error, plain bool) error {
	if f.before != nil {
		f.before()
	}
	if guard != nil {
		f.mu.Lock()
		target := WakeTarget{Provider: "cli-claude"}
		if plain {
			target.Account = "claude.1"
		}
		if f.target != nil {
			target = *f.target
		}
		f.mu.Unlock()
		if err := guard(ctx, target); err != nil {
			return err
		}
		if f.afterGuard != nil {
			f.afterGuard()
		}
	}
	f.mu.Lock()
	if f.err != nil {
		defer f.mu.Unlock()
		return f.err
	}
	if f.sent == nil {
		f.sent, f.contents = map[string]int{}, map[string]string{}
	}
	f.sent[requestID]++
	f.contents[requestID] = content
	if f.plain == nil {
		f.plain = map[string]bool{}
	}
	f.plain[requestID] = plain
	crash := f.crashes > 0
	if crash {
		f.crashes--
	}
	f.mu.Unlock()
	if crash {
		panic("the server stopped after the message was sent")
	}
	return nil
}

func (f *fakeSender) delivered() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func (f *fakeSender) times(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[id]
}

type waitWorld struct {
	*tunnelEnv
	sch    *schedule.Service
	sender *fakeSender
	conv   int64
	other  int64
}

func newWaitWorld(t *testing.T) *waitWorld {
	t.Helper()
	e := newTunnelEnv(t, envOptions{tweak: func(s *Service) { s.poll = time.Hour }})
	w := &waitWorld{tunnelEnv: e, sender: &fakeSender{}}
	w.sch = schedule.New(e.s.db, nil, schedule.Options{Clock: e.s.now})
	if err := e.s.Attach(w.sch); err != nil {
		t.Fatal(err)
	}
	e.s.SetWakeSender(w.sender)
	mustExec(t, e.s.db, `INSERT INTO conversations(workspace_id, owner_id, agent_id, title) VALUES (1, 1, 100, 'talk')`)
	w.conv = 1
	mustExec(t, e.s.db, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method, node_id) VALUES (1, 'claude', 1, 'connected', 'claude.ai', ?)`, e.node.NodeID)
	mustExec(t, e.s.db, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method) VALUES (1, 'codex', 1, 'connected', 'chatgpt')`)
	mustExec(t, e.s.db, `INSERT INTO cli_sessions(conversation_id, account_id, session_id, used) VALUES (1, 1, 's', 1)`)
	w.other = 2
	return w
}

func (w *waitWorld) wait(user int, node int64, entry int64, hours int) *httpResult {
	w.t.Helper()
	body := fmt.Sprintf(`{"workspace":1,"conversation":%d,"entry":%d,"content":"Plan the week","hours":%d}`, w.conv, entry, hours)
	rec := w.request("POST", fmt.Sprintf("/api/me/nodes/%d/waits", node), body, user, "192.0.2.1:1")
	return &httpResult{code: rec.Code, body: rec.Body.String()}
}

type httpResult struct {
	code int
	body string
}

func (w *waitWorld) mustWait(entry int64, hours int) {
	w.t.Helper()
	if r := w.wait(1, w.node.NodeID, entry, hours); r.code != 201 {
		w.t.Fatalf("creating a wait: %d %s", r.code, r.body)
	}
}

func (w *waitWorld) state(id int64) (state, reason, content string) {
	w.t.Helper()
	if err := w.s.db.QueryRow(`SELECT state, reason, content FROM node_waits WHERE id=?`, id).Scan(&state, &reason, &content); err != nil {
		w.t.Fatal(err)
	}
	return state, reason, content
}

func (w *waitWorld) connect(credential string, user, node int64) {
	w.t.Helper()
	w.upHealthy(user, node, credential, graceHealthy(1800))
}

func graceHealthy(seconds int) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = io.WriteString(rw, goodHealth)
		case "/grace":
			if seconds == 0 {
				http.NotFound(rw, r)
				return
			}
			_, _ = fmt.Fprintf(rw, `{"grace_seconds":%d}`, seconds)
		default:
			http.NotFound(rw, r)
		}
	})
}

func (w *waitWorld) run() {
	w.t.Helper()
	w.sch.RunDue(context.Background())
}

func (w *waitWorld) count(query string, args ...any) (n int) {
	w.t.Helper()
	if err := w.s.db.QueryRow(query, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestAWaitRunsOnceWhenTheComputerConnects(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 0)
	w.mustWait(2, 0)
	if n := w.count(`SELECT count(*) FROM node_waits`); n != 1 {
		t.Fatalf("the same message waited twice made %d rows", n)
	}
	w.run()
	if w.sender.delivered() != 0 {
		t.Fatal("a message was sent while the computer was offline")
	}
	w.connect(w.node.Credential, 1, w.node.NodeID)
	w.awaitWake(t)
	w.run()
	w.run()
	if w.sender.times("node-wait:1") != 1 || w.sender.delivered() != 1 {
		t.Fatalf("sent %v", w.sender.sent)
	}
	if got := w.sender.contents["node-wait:1"]; got != "Plan the week" {
		t.Fatalf("the message sent was %q", got)
	}
	if state, _, content := w.state(1); state != "sent" || content != "" {
		t.Fatalf("the wait is %q holding %q", state, content)
	}
	if n := w.count(`SELECT count(*) FROM notifications WHERE kind='node_wake' AND user_id=1`); n != 1 {
		t.Fatalf("%d notifications for the wake", n)
	}
	var ref string
	if err := w.s.db.QueryRow(`SELECT ref FROM notifications WHERE kind='node_wake'`).Scan(&ref); err != nil || strings.Contains(ref, "Plan") {
		t.Fatalf("the notification's reference %q (%v) must hold no text", ref, err)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action='node_wait_created'`); n != 1 {
		t.Fatalf("%d audit events for the wait", n)
	}
}

func TestAWaitNeverRunsForAnotherPersonAnotherNodeOrAChangedPlacement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(w *waitWorld)
		reason string
	}{
		{"the conversation's slot moved to another account", func(w *waitWorld) {
			mustExec(t, w.s.db, `INSERT INTO cli_sessions(conversation_id, account_id, session_id, used) VALUES (1, 2, 's2', 5)`)
		}, reasonPlacement},
		{"the account of the slot was connected again", func(w *waitWorld) {
			mustExec(t, w.s.db, `UPDATE cli_accounts SET node_id=NULL WHERE id=1`)
			mustExec(t, w.s.db, `UPDATE cli_accounts SET node_id=? WHERE id=1`, w.node.NodeID)
		}, reasonPlacement},
		{"the workspace is no longer served by the computer", func(w *waitWorld) {
			mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, w.node.NodeID)
		}, reasonAccount},
		{"the workspace turned computers off", func(w *waitWorld) {
			mustExec(t, w.s.db, `UPDATE workspaces SET nodes='off' WHERE id=1`)
		}, reasonAccount},
		{"the owner is disabled", func(w *waitWorld) {
			mustExec(t, w.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00.000Z' WHERE id=1`)
		}, reasonAccount},
		{"the conversation is archived", func(w *waitWorld) {
			mustExec(t, w.s.db, `UPDATE conversations SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=1`)
		}, reasonAccount},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWaitWorld(t)
			w.mustWait(2, 0)
			w.connect(w.node.Credential, 1, w.node.NodeID)
			w.awaitWake(t)
			tc.change(w)
			w.run()
			if w.sender.delivered() != 0 {
				t.Fatalf("sent %v", w.sender.sent)
			}
			if state, reason, content := w.state(1); state != "refused" || reason != tc.reason || content != "" {
				t.Fatalf("the wait is %q for %q holding %q, want refused for %q", state, reason, content, tc.reason)
			}
		})
	}
}

func TestAWaitOfOneComputerIsNotRunByAnother(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 0)
	second := w.granted(1, 3)
	w.connect(second.Credential, 1, second.NodeID)
	w.run()
	if w.sender.delivered() != 0 {
		t.Fatalf("the other computer connecting sent %v", w.sender.sent)
	}
	if state, _, _ := w.state(1); state != "open" {
		t.Fatalf("the wait is %q", state)
	}
}

func TestAnotherPersonCannotWaitSeeOrCancelAComputersMessages(t *testing.T) {
	w := newWaitWorld(t)
	if r := w.wait(2, w.node.NodeID, 2, 0); r.code != 404 {
		t.Fatalf("another person's wait on this computer: %d", r.code)
	}
	w.mustWait(2, 0)
	if rec := w.request("DELETE", fmt.Sprintf("/api/me/nodes/%d/waits/1", w.node.NodeID), "", 2, "192.0.2.1:1"); rec.Code != 404 {
		t.Fatalf("another person canceling: %d", rec.Code)
	}
	rec := w.request("GET", "/api/me/nodes/waits", "", 2, "192.0.2.1:1")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "Studio") || !strings.Contains(rec.Body.String(), `"waits":[]`) {
		t.Fatalf("another person's list: %d %s", rec.Code, rec.Body)
	}
	if rec := w.request("GET", "/api/me/nodes/waits", "", 1, "192.0.2.1:1"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"entry":2`) {
		t.Fatalf("the owner's list: %d %s", rec.Code, rec.Body)
	}
	if state, _, _ := w.state(1); state != "open" {
		t.Fatalf("the wait is %q", state)
	}
	if rec := w.request("POST", fmt.Sprintf("/api/me/nodes/%d/waits", w.node.NodeID), `{"workspace":1,"conversation":1,"entry":3,"content":"x","hours":1}`, 0, "192.0.2.1:1"); rec.Code != 401 {
		t.Fatalf("no session: %d", rec.Code)
	}
}

func TestAnExpiredOrCanceledWaitStartsNothing(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 1)
	w.mustWait(3, 0)
	w.mustWait(4, 0)
	if rec := w.request("DELETE", fmt.Sprintf("/api/me/nodes/%d/waits/2", w.node.NodeID), "", 1, "192.0.2.1:1"); rec.Code != 204 {
		t.Fatalf("canceling: %d", rec.Code)
	}
	if rec := w.request("DELETE", fmt.Sprintf("/api/me/nodes/%d/waits/2", w.node.NodeID), "", 1, "192.0.2.1:1"); rec.Code != 404 {
		t.Fatalf("canceling twice: %d", rec.Code)
	}
	w.advance(2 * time.Hour)
	w.run()
	if state, reason, content := w.state(1); state != "expired" || reason != "expired" || content != "" {
		t.Fatalf("the short wait is %q %q %q", state, reason, content)
	}
	w.connect(w.node.Credential, 1, w.node.NodeID)
	w.awaitWake(t)
	w.run()
	if w.sender.times("node-wait:1") != 0 || w.sender.times("node-wait:2") != 0 {
		t.Fatalf("an expired or canceled wait was sent: %v", w.sender.sent)
	}
	if w.sender.times("node-wait:3") != 1 {
		t.Fatalf("the live wait was not sent: %v", w.sender.sent)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action='node_wait_canceled'`); n != 1 {
		t.Fatalf("%d audit events for the cancel, want 1 and none for the refused repeat", n)
	}
}

func TestAWaitExpiresOnTheSchedulerWithoutAnyConnection(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 1)
	if w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=?`, string(KindWaitExpire)) != 1 {
		t.Fatal("no expiry job was queued")
	}
	w.advance(30 * time.Minute)
	w.run()
	if state, _, _ := w.state(1); state != "open" {
		t.Fatalf("a wait still in its hour is %q", state)
	}
	w.advance(31 * time.Minute)
	w.run()
	if state, _, content := w.state(1); state != "expired" || content != "" {
		t.Fatalf("the wait after its hour is %q holding %q", state, content)
	}
}

func TestACancelOrAMoveWhileTheDispatchIsPausedSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(w *waitWorld)
		state  string
	}{
		{"canceled", func(w *waitWorld) {
			if rec := w.request("DELETE", fmt.Sprintf("/api/me/nodes/%d/waits/1", w.node.NodeID), "", 1, "192.0.2.1:1"); rec.Code != 204 {
				t.Errorf("canceling: %d", rec.Code)
			}
		}, "canceled"},
		{"moved", func(w *waitWorld) {
			mustExec(t, w.s.db, `INSERT INTO cli_sessions(conversation_id, account_id, session_id, used) VALUES (1, 2, 's2', 5)`)
		}, "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWaitWorld(t)
			w.mustWait(2, 0)
			w.connect(w.node.Credential, 1, w.node.NodeID)
			p := w.pauseAt("wake-guard")
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.run()
			}()
			p.wait(t)
			tc.change(w)
			w.resume("wake-guard", p)
			<-done
			if w.sender.delivered() != 0 {
				t.Fatalf("a paused dispatch sent %v after the wait changed", w.sender.sent)
			}
			if state, _, content := w.state(1); state != tc.state || content != "" {
				t.Fatalf("the wait is %q holding %q, want %q", state, content, tc.state)
			}
		})
	}
}

func TestAServerThatStopsAfterSendingSendsNothingTwice(t *testing.T) {
	w := newWaitWorld(t)
	w.sender.crashes = 1
	w.mustWait(2, 0)
	w.connect(w.node.Credential, 1, w.node.NodeID)
	w.awaitWake(t)
	w.run()
	if state, _, _ := w.state(1); state != "sending" {
		t.Fatalf("after the crash the wait is %q", state)
	}
	w.advance(10 * time.Minute)
	w.run()
	if w.sender.delivered() != 1 {
		t.Fatalf("the retry made %d different messages: %v", w.sender.delivered(), w.sender.sent)
	}
	if w.sender.times("node-wait:1") != 2 {
		t.Fatalf("the retry used another request id: %v", w.sender.sent)
	}
	if state, _, _ := w.state(1); state != "sent" {
		t.Fatalf("the wait is %q", state)
	}
	if n := w.count(`SELECT count(*) FROM notifications WHERE kind='node_wake'`); n != 1 {
		t.Fatalf("%d notifications", n)
	}
}

func TestAConversationThatRefusesTheMessageEndsTheWaitAndAnOutageKeepsIt(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 0)
	w.mustWait(3, 0)
	w.sender.err = fmt.Errorf("%w: conversation_archived", ErrWakeRefused)
	w.connect(w.node.Credential, 1, w.node.NodeID)
	w.awaitWake(t)
	w.run()
	for id := int64(1); id <= 2; id++ {
		if state, reason, content := w.state(id); state != "refused" || reason != "refused" || content != "" {
			t.Fatalf("wait %d is %q %q holding %q", id, state, reason, content)
		}
	}
	w2 := newWaitWorld(t)
	w2.mustWait(2, 0)
	w2.sender.err = fmt.Errorf("the agent runtime is down")
	w2.connect(w2.node.Credential, 1, w2.node.NodeID)
	w2.run()
	if state, _, content := w2.state(1); state != "sending" || content == "" {
		t.Fatalf("an outage made the wait %q holding %q", state, content)
	}
	w2.sender.mu.Lock()
	w2.sender.err = nil
	w2.sender.mu.Unlock()
	w2.advance(time.Hour)
	w2.run()
	if w2.sender.times("node-wait:1") != 1 {
		t.Fatalf("the retry sent %v", w2.sender.sent)
	}
	if state, _, content := w2.state(1); state != "sent" || content != "" {
		t.Fatalf("after the retry the wait is %q holding %q", state, content)
	}
}

func TestWaitsAreLimitedBoundedAndOnlyForAComputerThatIsOffline(t *testing.T) {
	w := newWaitWorld(t)
	for _, hours := range []int{-1, 73, 100} {
		if r := w.wait(1, w.node.NodeID, 2, hours); r.code != 400 {
			t.Fatalf("%d hours: %d %s", hours, r.code, r.body)
		}
	}
	if r := w.wait(1, w.node.NodeID, 2, 72); r.code != 201 {
		t.Fatalf("72 hours: %d %s", r.code, r.body)
	}
	for entry := int64(3); entry <= 21; entry++ {
		if r := w.wait(1, w.node.NodeID, entry, 1); r.code != 201 {
			t.Fatalf("wait %d: %d %s", entry, r.code, r.body)
		}
	}
	if r := w.wait(1, w.node.NodeID, 99, 1); r.code != 409 || !strings.Contains(r.body, "node_wait_limit") {
		t.Fatalf("the twenty-first: %d %s", r.code, r.body)
	}
	if n := w.count(`SELECT count(*) FROM node_waits WHERE state='open'`); n != MaxOpenWaits {
		t.Fatalf("%d open", n)
	}
	w.connect(w.node.Credential, 1, w.node.NodeID)
	if r := w.wait(1, w.node.NodeID, 100, 1); r.code != 409 || !strings.Contains(r.body, "node_wait_unavailable") {
		t.Fatalf("a wait for a computer that is online: %d %s", r.code, r.body)
	}
}

func TestTheOfferNamesTheComputerOnlyWhenItIsOfflineAndHoldsTheConversation(t *testing.T) {
	w := newWaitWorld(t)
	offer := func() string {
		rec := w.request("GET", "/api/me/nodes/waits?workspace=1&conversation=1", "", 1, "192.0.2.1:1")
		if rec.Code != 200 {
			t.Fatalf("offer: %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if got := offer(); !strings.Contains(got, `"offer":{"node":`) {
		t.Fatalf("an offline computer was not offered: %s", got)
	}
	if rec := w.request("GET", "/api/me/nodes/waits?workspace=1&conversation=1", "", 2, "192.0.2.1:1"); !strings.Contains(rec.Body.String(), `"offer":null`) {
		t.Fatalf("another person was offered a wait: %s", rec.Body)
	}
	for _, query := range []string{"?workspace=1", "?conversation=1", "?workspace=x&conversation=1", "?workspace=-1&conversation=1"} {
		if rec := w.request("GET", "/api/me/nodes/waits"+query, "", 1, "192.0.2.1:1"); rec.Code != 400 {
			t.Fatalf("%s: %d", query, rec.Code)
		}
	}
	w.connect(w.node.Credential, 1, w.node.NodeID)
	if got := offer(); !strings.Contains(got, `"offer":null`) {
		t.Fatalf("an online computer was offered: %s", got)
	}
}

func TestAComputersGraceIsReadAfterItsFirstHealthCheckAndBoundedByTheServer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.Handler
		want    time.Duration
	}{
		{"a new computer says 30 minutes", graceHealthy(1800), 30 * time.Minute},
		{"a new computer says one minute", graceHealthy(60), time.Minute},
		{"an older computer has no such route", graceHealthy(0), DefaultTunnelGrace},
		{"more than 30 minutes is not believed", graceHealthy(1801), DefaultTunnelGrace},
		{"less than a minute is not believed", graceHealthy(59), DefaultTunnelGrace},
		{"another field is not believed", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				_, _ = io.WriteString(rw, goodHealth)
				return
			}
			_, _ = io.WriteString(rw, `{"grace_seconds":900,"extra":1}`)
		}), DefaultTunnelGrace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWaitWorld(t)
			w.upHealthy(1, w.node.NodeID, w.node.Credential, tc.handler)
			eventually(t, "the grace to be read", func() bool { return w.s.Grace(context.Background(), w.node.NodeID) == tc.want })
		})
	}
}

func TestAnOlderServersHealthAnswerStaysExactlySevenFields(t *testing.T) {
	var fields map[string]any
	rec := healthReplyJSON(t)
	if err := jsonUnmarshal(rec, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "previous")
	if len(fields) != 7 {
		t.Fatalf("health has %d fields: %v", len(fields), fields)
	}
	if _, ok := fields["grace_seconds"]; ok {
		t.Fatal("the grace is in the health answer: an older server would drop the tunnel")
	}
}

func TestTheGraceRouteAnswersTheComputersOwnGraceAndNothingElse(t *testing.T) {
	for _, tc := range []struct {
		grace time.Duration
		want  string
	}{
		{0, `{"grace_seconds":600}`},
		{30 * time.Minute, `{"grace_seconds":1800}`},
		{time.Minute, `{"grace_seconds":60}`},
	} {
		h := nodeWorkerAPI(nil, graceMount(tc.grace))
		rec := serveOnce(h, http.MethodGet, "/grace")
		if rec.status != 200 || strings.TrimSpace(rec.body) != tc.want {
			t.Fatalf("grace %v answered %d %q, want %s", tc.grace, rec.status, rec.body, tc.want)
		}
		if serveOnce(h, http.MethodPost, "/grace").status != http.StatusMethodNotAllowed {
			t.Fatal("POST /grace was served")
		}
	}
}

func TestAComputerThatConnectsFromANewAddressIsToldOnceAndNeverForTheAddressItPairedFrom(t *testing.T) {
	w := newWaitWorld(t)
	peer, err := w.s.connectable(context.Background(), w.node.Credential)
	if err != nil {
		t.Fatal(err)
	}
	notices := func() int {
		return w.count(`SELECT count(*) FROM notifications WHERE kind='node_new_address' AND user_id=1`)
	}
	w.s.noteAddress(context.Background(), peer, "192.0.2.2")
	if notices() != 0 {
		t.Fatal("the address the computer paired from was reported as new")
	}
	mustExec(t, w.s.db, `UPDATE nodes SET last_seen_at=?, last_address='192.0.2.2' WHERE id=?`, w.s.now().UnixMilli(), w.node.NodeID)
	w.s.noteAddress(context.Background(), peer, "198.51.100.7")
	if notices() != 1 {
		t.Fatalf("a new address made %d notices", notices())
	}
	w.s.noteAddress(context.Background(), peer, "198.51.100.7")
	w.s.noteAddress(context.Background(), peer, "192.0.2.2")
	if notices() != 1 {
		t.Fatalf("a known address made %d notices", notices())
	}
	var ref string
	if err := w.s.db.QueryRow(`SELECT ref FROM notifications WHERE kind='node_new_address'`).Scan(&ref); err != nil || !strings.Contains(ref, "198.51.100.7") {
		t.Fatalf("the notice's reference is %q (%v)", ref, err)
	}
	w.advance(31 * 24 * time.Hour)
	w.s.noteAddress(context.Background(), peer, "198.51.100.7")
	if notices() != 2 {
		t.Fatalf("an address unused for 31 days made %d notices in all, want 2", notices())
	}
	if n := w.count(`SELECT count(*) FROM node_addresses WHERE node_id=?`, w.node.NodeID); n > addressCap {
		t.Fatalf("%d addresses kept", n)
	}
	for i := 0; i < addressCap+10; i++ {
		w.s.noteAddress(context.Background(), peer, fmt.Sprintf("203.0.113.%d", i))
	}
	if n := w.count(`SELECT count(*) FROM node_addresses WHERE node_id=?`, w.node.NodeID); n != addressCap {
		t.Fatalf("%d addresses kept, want %d", n, addressCap)
	}
}

func TestANewAddressIsNotReportedToAComputerThatServesNoWorkspaceOfTheOwner(t *testing.T) {
	w := newWaitWorld(t)
	peer, err := w.s.connectable(context.Background(), w.node.Credential)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, w.s.db, `UPDATE nodes SET last_seen_at=?, last_address='192.0.2.2' WHERE id=?`, w.s.now().UnixMilli(), w.node.NodeID)
	mustExec(t, w.s.db, `UPDATE workspaces SET nodes='off'`)
	w.s.noteAddress(context.Background(), peer, "198.51.100.8")
	if n := w.count(`SELECT count(*) FROM notifications WHERE kind='node_new_address'`); n != 0 {
		t.Fatalf("%d notices for a workspace with computers off", n)
	}
}

func healthReplyJSON(t *testing.T) []byte {
	t.Helper()
	data, err := json.Marshal(healthReply(context.Background(), nil))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

type served struct {
	status int
	body   string
}

func serveOnce(h http.Handler, method, path string) served {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return served{rec.Code, rec.Body.String()}
}

func (w *waitWorld) awaitWake(t *testing.T) {
	t.Helper()
	eventually(t, "the wake job", func() bool {
		return w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=?`, string(KindWake)) == 1
	})
}
