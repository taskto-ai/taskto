//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func (e *turnEnv) stepping(d time.Duration) {
	var mu sync.Mutex
	now := time.Now()
	e.svc.clock = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
		return now
	}
}

func (e *turnEnv) openAt(user, conversation, node int64, r row, id, boot string, deadlineIn time.Duration) {
	e.t.Helper()
	now := time.Now().UnixMilli()
	if _, err := e.db.Exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot,
		started_at, deadline_at, tools_nonce, node_boot) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, id, node, user, e.ws, conversation, r.id, r.generation, string(r.ref.cli), r.ref.number(), now, now+deadlineIn.Milliseconds(),
		strings.Repeat("n", 24), boot); err != nil {
		e.t.Fatal(err)
	}
}

func (e *turnEnv) lose(id string) {
	e.t.Helper()
	if ok, err := e.svc.endNodeTurn(context.Background(), id, nodeEnd{kind: "lost", status: cliworker.StatusFailed, text: lostText}); err != nil || !ok {
		e.t.Fatalf("losing %s: %v %v", id, ok, err)
	}
}

func lost(e *turnEnv, id string) nodeRow {
	e.t.Helper()
	r, err := e.svc.nodeRowByExecution(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *turnEnv) bootOf(execution string) string {
	e.t.Helper()
	var boot string
	if err := e.db.QueryRow(`SELECT node_boot FROM node_turns WHERE execution = ?`, execution).Scan(&boot); err != nil {
		e.t.Fatal(err)
	}
	return boot
}

func (e *turnEnv) owed(execution string) bool {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM node_turns t WHERE t.execution = ? AND `+owedStop, execution).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n == 1
}

func (e *turnEnv) replay(conv int64, id string) (int, []cliworker.Event) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	code, events, _ := e.postWith(ctx, conv, "/cli/turn", turnBody{Turn: strings.TrimPrefix(id, fmt.Sprintf("c%d-", conv)), CLI: "claude", Model: "default", Prompt: "hello"})
	return code, events
}

func lastEvent(events []cliworker.Event) cliworker.Event {
	if len(events) == 0 {
		return cliworker.Event{}
	}
	return events[len(events)-1]
}

func hasDone(events []cliworker.Event) bool { return lastEvent(events).Type == cliworker.EventDone }

func (n *realNode) starts() []seenRequest {
	var out []seenRequest
	for _, r := range n.requests() {
		if r.method == http.MethodPost && r.path == "/turns" {
			out = append(out, r)
		}
	}
	return out
}

func (n *realNode) stops() []string {
	var out []string
	for _, r := range n.requests() {
		if r.method == http.MethodPost && strings.HasSuffix(r.path, "/stop") {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(r.path, "/turns/"), "/stop"))
		}
	}
	return out
}

func lostSetup(t *testing.T) (*turnEnv, *realNode, row, int64, string) {
	t.Helper()
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 30*time.Minute)
	n.restart("boot2")
	e.svc.poll = 5 * time.Millisecond
	return e, n, r, conv, id
}

func TestOnlyAChangedBootEndsALostRow(t *testing.T) {
	cases := []struct {
		name         string
		rowBoot      string
		nodeBoot, os string
		kind         string
	}{
		{"a restart on linux", "boot1", "boot2", "linux", "lost"},
		{"the same boot", "boot1", "boot1", "linux", "revoked"},
		{"a restart on macos", "boot1", "boot2", "darwin", "revoked"},
		{"no recorded boot", "", "boot2", "linux", "revoked"},
		{"no boot reported", "boot1", "", "linux", "revoked"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newTurnEnv(t)
			n := e.realNode(e.owner.id, clitest.Scenario{})
			r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
			conv := e.conversation(e.owner)
			id := fmtID(conv, "t1")
			e.openAt(e.owner.id, conv, n.id, r, id, c.rowBoot, 30*time.Minute)
			n.restart("x")
			n.setBoot(c.nodeBoot, c.os)
			e.svc.poll = 5 * time.Millisecond
			e.replay(conv, id)
			if got := e.endKind(id); got != c.kind {
				t.Fatalf("a 404 with %q then %q on %s ended the row as %q, not %q", c.rowBoot, c.nodeBoot, c.os, got, c.kind)
			}
			if c.kind == "revoked" && len(n.stops()) != 1 {
				t.Fatalf("a row that ended unproven was not stopped: %v", n.stops())
			}
		})
	}
}

func TestWindowsReplayNeedsChangedBootAndGone(t *testing.T) {
	for _, tc := range []struct{ paired, reported, boot, previous, kind string }{
		{"windows", "windows", "boot2", "gone", "lost"},
		{"windows", "windows", "boot2", "unknown", "revoked"},
		{"windows", "windows", "boot2", "", "revoked"},
		{"windows", "windows", "boot1", "gone", "revoked"},
		{"windows", "linux", "boot2", "", "revoked"},
		{"linux", "windows", "boot2", "gone", "revoked"},
		{"darwin", "darwin", "boot2", "gone", "revoked"},
		{"darwin", "darwin", "boot2", "", "revoked"},
	} {
		t.Run(tc.paired+"-"+tc.reported+"-"+tc.boot+"-"+tc.previous, func(t *testing.T) {
			e, n, _, conv, id := lostSetup(t)
			if _, err := e.db.Exec(`UPDATE nodes SET os = ? WHERE id = ?`, tc.paired, n.id); err != nil {
				t.Fatal(err)
			}
			n.mu.Lock()
			n.osName, n.boot, n.previous = tc.reported, tc.boot, tc.previous
			n.mu.Unlock()
			e.replay(conv, id)
			if kind := e.endKind(id); kind != tc.kind {
				t.Fatal("end", kind)
			}
			if tc.kind == "revoked" {
				if len(n.stops()) != 1 || len(n.starts()) != 0 {
					t.Fatal("a lost turn without proof must be stopped")
				}
				return
			}
			code, events := e.replay(conv, id)
			if code != http.StatusOK || lastEvent(events).Status != cliworker.StatusOK || len(n.starts()) != 1 {
				t.Fatal("expected one replacement", code)
			}
		})
	}
}

func TestAReplayNeedsACompleteHealthReply(t *testing.T) {
	const fields = `"version":"v1","os":"windows","boot":"boot2","previous":"gone","clis":{}`
	for name, body := range map[string]string{
		"protocol 2":           `{` + fields + `,"protocol":2,"arch":"amd64","allow_unprompted":false}`,
		"no arch":              `{` + fields + `,"protocol":1,"allow_unprompted":false}`,
		"no allow_unprompted":  `{` + fields + `,"protocol":1,"arch":"amd64"}`,
		"a null arch":          `{` + fields + `,"protocol":1,"arch":null,"allow_unprompted":false}`,
		"complete, as a check": `{` + fields + `,"protocol":1,"arch":"amd64","allow_unprompted":false}`,
	} {
		t.Run(name, func(t *testing.T) {
			e, n, _, conv, id := lostSetup(t)
			if _, err := e.db.Exec(`UPDATE nodes SET os = 'windows' WHERE id = ?`, n.id); err != nil {
				t.Fatal(err)
			}
			n.mu.Lock()
			n.rawHealth = body
			n.mu.Unlock()
			e.replay(conv, id)
			want := "revoked"
			if strings.HasPrefix(name, "complete") {
				want = "lost"
			}
			if kind := e.endKind(id); kind != want {
				t.Fatal("end", kind)
			}
		})
	}
}

func TestALostTurnIsReplacedOnceAtTheSameDeadline(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	var deadline int64
	if err := e.db.QueryRow(`SELECT deadline_at FROM node_turns WHERE execution = ?`, id).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if _, events := e.replay(conv, id); hasDone(events) {
		t.Fatalf("the replay that found the loss ended with a done: %+v", events)
	}
	if time.Since(began) > 3*time.Second {
		t.Fatalf("the replay that found the loss took %s: a lost turn is not retried", time.Since(began))
	}
	if e.endKind(id) != "lost" {
		t.Fatalf("first row = %q", e.endKind(id))
	}
	drained := make(chan struct{})
	go func() {
		e.svc.wg.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("the background reader of a lost turn kept retrying it")
	}
	code, events := e.replay(conv, id)
	if code != http.StatusOK {
		t.Fatalf("second replay = %d", code)
	}
	d := lastEvent(events)
	if d.Type != cliworker.EventDone || d.Status != cliworker.StatusOK || !strings.Contains(d.Text, "hello") {
		t.Fatalf("done = %+v", d)
	}
	var sawInterrupted bool
	for _, ev := range events {
		sawInterrupted = sawInterrupted || ev.Type == cliworker.EventInterrupted
	}
	if !sawInterrupted {
		t.Fatal("no interrupted event told the reader to reset")
	}
	var attempts int
	var second int64
	var boot string
	if err := e.db.QueryRow(`SELECT count(*), max(deadline_at), max(node_boot) FROM node_turns WHERE turn_id = ?`, id).Scan(&attempts, &second, &boot); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || second != deadline || boot != "boot2" {
		t.Fatalf("attempts = %d, deadline %d vs %d, boot %q", attempts, second, deadline, boot)
	}
	starts := n.starts()
	if len(starts) != 1 {
		t.Fatalf("the computer was started %d times", len(starts))
	}
	var spec cliworker.NodeTurnSpec
	if err := json.Unmarshal(starts[0].body, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.ID != "r2-"+id || !strings.HasPrefix(spec.Prompt, interruptedNote) || spec.FallbackSession == "" || spec.FallbackSession == spec.Session {
		t.Fatalf("start = id %q fallback %q session %q prompt %q", spec.ID, spec.FallbackSession, spec.Session, spec.Prompt)
	}
	if spec.TTLMillis > 30*60*1000 || spec.TTLMillis <= 0 {
		t.Fatalf("ttl = %d: the replacement must keep the original deadline", spec.TTLMillis)
	}
	if got := n.count(http.MethodGet, "/turns/r2-"+id+"/events"); got == 0 {
		t.Fatal("the replacement was read by another name than its wire id")
	}
	again := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(n.starts()) != 1 || lastEvent(again).Status != cliworker.StatusOK {
		t.Fatalf("a third replay started %d computers' turns", len(n.starts()))
	}
}

func TestAReplacementsEventsAndEndSitAboveTheFirstAttempts(t *testing.T) {
	e, _, _, conv, id := lostSetup(t)
	e.replay(conv, id)
	_, events := e.replay(conv, id)
	var floor int
	for _, ev := range events {
		if ev.Type == cliworker.EventInterrupted {
			continue
		}
		if ev.Seq <= max(floor, seqStride) {
			t.Fatalf("event %s has seq %d after %d: the sidecar would drop it as already seen", ev.Type, ev.Seq, max(floor, seqStride))
		}
		floor = ev.Seq
	}
	if d := lastEvent(events); floor != d.Seq || d.Type != cliworker.EventDone {
		t.Fatalf("done seq = %d", d.Seq)
	}
	if d := lastEvent(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Seq != seqStride+cliworker.NodeMaxTurnEvents+1 {
		t.Fatalf("a replayed recorded done of a replacement has seq %d", d.Seq)
	}
	e2 := newTurnEnv(t)
	n2 := e2.realNode(e2.owner.id, clitest.Scenario{})
	e2.accountOnNode(n2, "claude", cliworker.Claude, 1)
	c2 := e2.conversation(e2.owner)
	e2.turn(c2, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := lastEvent(e2.turn(c2, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Seq != cliworker.NodeMaxTurnEvents+1 {
		t.Fatalf("a replayed recorded done has seq %d", d.Seq)
	}
}

func TestASecondLossIsFinal(t *testing.T) {
	e, n, r, conv, id := lostSetup(t)
	e.lose(id)
	if _, err := e.db.Exec(`INSERT INTO node_turns (execution, turn_id, attempt, node_boot, node_id, user_id, workspace_id, conversation_id, account_id, generation,
		cli, slot, started_at, deadline_at, tools_nonce)
		SELECT ?, turn_id, 2, 'boot2', node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, ? FROM node_turns WHERE execution = ?`,
		id+"~r2", strings.Repeat("m", 24), id); err != nil {
		t.Fatal(err)
	}
	e.lose(id + "~r2")
	_, events := e.replay(conv, id)
	if d := lastEvent(events); d.Type != cliworker.EventDone || d.Status != cliworker.StatusFailed || d.Text != lostText {
		t.Fatalf("done = %+v", d)
	}
	if e.rows() != 2 || len(n.starts()) != 0 {
		t.Fatalf("rows = %d, starts = %d: a second loss was replaced", e.rows(), len(n.starts()))
	}
	_ = r
}

func TestALostRowWithNoBootIsNeverReplaced(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	e.lose(id)
	_, events := e.replay(conv, id)
	if d := lastEvent(events); d.Type != cliworker.EventDone || d.Status != cliworker.StatusFailed || d.Text != lostText {
		t.Fatalf("done = %+v", d)
	}
	if e.rows() != 1 || len(n.starts()) != 0 {
		t.Fatalf("rows = %d, starts = %d", e.rows(), len(n.starts()))
	}
	if err := e.svc.placed().StopTurn(context.Background(), e.owner.id, id); err != nil {
		t.Fatal(err)
	}
	if e.rows() != 1 {
		t.Fatalf("a stop claimed a replacement slot of a row with no boot: %d rows", e.rows())
	}
}

func TestNoReplacementPastTheDeadline(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	e.lose(id)
	e.stepping(31 * time.Minute)
	_, events := e.replay(conv, id)
	if d := lastEvent(events); d.Status != cliworker.StatusFailed || d.Text != lostText {
		t.Fatalf("done = %+v", d)
	}
	if e.rows() != 1 || len(n.starts()) != 0 {
		t.Fatalf("rows = %d, starts = %d", e.rows(), len(n.starts()))
	}
}

func TestNoReplacementWhenTheAccountMovedOrWasRepinned(t *testing.T) {
	t.Run("moved", func(t *testing.T) {
		e, n, _, conv, id := lostSetup(t)
		e.lose(id)
		other := e.realNode(e.owner.id, clitest.Scenario{})
		expect(e.t, e.owner.patch("claude", map[string]any{"node_id": other.id}), http.StatusOK)
		_, events := e.replay(conv, id)
		if d := lastEvent(events); d.Status != cliworker.StatusFailed || d.Text != lostText {
			t.Fatalf("done = %+v", d)
		}
		if len(n.starts())+len(other.starts()) != 0 {
			t.Fatal("a lost turn was replaced on another computer")
		}
	})
	t.Run("repinned", func(t *testing.T) {
		e, n, _, conv, id := lostSetup(t)
		e.lose(id)
		other := e.realNode(e.owner.id, clitest.Scenario{})
		expect(e.t, e.owner.patch("claude", map[string]any{"node_id": other.id}), http.StatusOK)
		expect(e.t, e.owner.patch("claude", map[string]any{"node_id": n.id}), http.StatusOK)
		if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected', limits = NULL, limits_at = NULL WHERE user_id = ?`, e.owner.id); err != nil {
			t.Fatal(err)
		}
		if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != n.id || now.state != Connected || now.generation == lost(e, id).generation {
			t.Fatalf("the account is not on the same computer under a new pin: %+v", now)
		}
		_, events := e.replay(conv, id)
		if d := lastEvent(events); d.Status != cliworker.StatusFailed || d.Text != lostText {
			t.Fatalf("done = %+v", d)
		}
		if len(n.starts()) != 0 {
			t.Fatal("a lost turn was replaced for a changed account")
		}
	})
}

func TestAStoppedLostTurnIsNotReplaced(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	e.lose(id)
	if err := e.svc.placed().StopTurn(context.Background(), e.owner.id, id); err != nil {
		t.Fatal(err)
	}
	if ended, kind, _, _ := e.rowState(id + "~r2"); !ended || kind != "stopped" {
		t.Fatalf("the stop did not claim the slot: ended=%v kind=%q", ended, kind)
	}
	e.svc.mu.Lock()
	e.svc.stops = map[string]time.Time{}
	e.svc.mu.Unlock()
	_, events := e.replay(conv, id)
	if d := lastEvent(events); d.Type != cliworker.EventDone || d.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", d)
	}
	if len(n.starts()) != 0 || e.rows() != 2 {
		t.Fatalf("starts = %d, rows = %d: a stopped turn was replaced after the service forgot the stop", len(n.starts()), e.rows())
	}
}

func TestAStopAfterTheReplacementWonIsFollowed(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	e.lose(id)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if err := e.svc.placed().StopTurn(context.Background(), e.owner.id, id); err != nil {
		t.Fatal(err)
	}
	if len(n.starts()) != 1 || e.rows() != 2 {
		t.Fatalf("starts = %d, rows = %d", len(n.starts()), e.rows())
	}
}

func TestTwoReplaysStartOneReplacement(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	e.lose(id)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.replay(conv, id)
		}()
	}
	wg.Wait()
	if len(n.starts()) != 1 || e.rows() != 2 {
		t.Fatalf("starts = %d, rows = %d", len(n.starts()), e.rows())
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func TestAReplayThatFindsTheReplacementBeforeItsStartIsSentDoesNotEndIt(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	e.lose(id)
	var once, answered sync.Once
	absent := make(chan struct{})
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/turns/r2-"+id) {
			return false
		}
		sw := &statusWriter{ResponseWriter: rw}
		n.handler.ServeHTTP(sw, r)
		if sw.status == http.StatusNotFound {
			answered.Do(func() { close(absent) })
		}
		return true
	}
	n.mu.Unlock()
	secondDone, watched := make(chan []cliworker.Event, 1), make(chan []cliworker.Event, 1)
	e.svc.beforeNodeSend = func() {
		once.Do(func() {
			go func() {
				_, events := e.replay(conv, id)
				secondDone <- events
			}()
			go func() { watched <- e.watches(id) }()
			select {
			case <-absent:
			case <-time.After(10 * time.Second):
				t.Error("the computer never answered a follower that the replacement is absent")
			}
		})
	}
	_, first := e.replay(conv, id)
	second := <-secondDone
	if len(n.starts()) != 1 || e.rows() != 2 {
		t.Fatalf("starts = %d, rows = %d, first = %+v, second = %+v", len(n.starts()), e.rows(), lastEvent(first), lastEvent(second))
	}
	for _, events := range [][]cliworker.Event{first, second, <-watched} {
		if d := lastEvent(events); d.Status != cliworker.StatusOK {
			t.Fatalf("done = %+v", d)
		}
	}
}

func (e *turnEnv) watches(id string) (all []cliworker.Event) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	turn, found, err := e.svc.placed().FindTurn(ctx, e.owner.id, id, false)
	if err != nil || !found {
		e.t.Errorf("a follower found %v, %v", found, err)
		return nil
	}
	for seen := 0; ; {
		events, done, err := turn.Wait(ctx, seen)
		all = append(all, events...)
		if err != nil || done {
			return all
		}
		seen = lastEvent(all).Seq
	}
}

func TestAnotherUsersReplayFindsNoRow(t *testing.T) {
	e, n, _, conv, id := lostSetup(t)
	e.lose(id)
	if _, found, err := e.svc.placed().FindTurn(context.Background(), e.other.id, id, false); found || err != nil {
		t.Fatalf("another user found the turn: %v %v", found, err)
	}
	if err := e.svc.placed().StopTurn(context.Background(), e.other.id, id); err != nil {
		t.Logf("stop by another user: %v", err)
	}
	if e.rows() != 1 || len(n.starts()) != 0 || len(n.stops()) != 0 {
		t.Fatalf("rows = %d, starts = %d, stops = %d", e.rows(), len(n.starts()), len(n.stops()))
	}
	_ = conv
}

func TestTheBootIsReadFreshAtStart(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	n.setBoot("boot7", "linux")
	e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello"})
	if a, b := e.bootOf(fmtID(conv, "t1")), e.bootOf(fmtID(conv, "t2")); a != "boot1" || b != "boot7" {
		t.Fatalf("recorded boots %q and %q", a, b)
	}
}

func TestNoHealthNoRowAndNothingSent(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.badHealth = true
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v", d)
	}
	if e.rows() != 0 || len(n.requests()) != 0 {
		t.Fatalf("rows = %d, requests = %d: a turn was sent to a computer whose boot is unknown", e.rows(), len(n.requests()))
	}
}

func TestARestartDuringTheStartIsNotReplayedAndIsStopped(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.enter = func(r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/turns" {
			n.setBoot("boot9", "linux")
		}
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v", d)
	}
	var unknown int
	if err := e.db.QueryRow(`SELECT start_unknown FROM node_turns WHERE execution = ?`, id).Scan(&unknown); err != nil {
		t.Fatal(err)
	}
	if e.endKind(id) != "failed_start" || unknown != 1 {
		t.Fatalf("row = %q unknown=%d", e.endKind(id), unknown)
	}
	if got := n.stops(); len(got) != 1 || got[0] != id {
		t.Fatalf("stops = %v", got)
	}
}

func TestSessionFallbackIsSentForClaudeAndGrokOnly(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.accountOnNode(n, "codex", cliworker.Codex, 1)
	e.accountOnNode(n, "grok", cliworker.Grok, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	e.turn(conv, turnBody{Turn: "t2", CLI: "codex", Model: "default", Prompt: "hello"})
	e.turn(conv, turnBody{Turn: "t3", CLI: "grok", Model: "default", Prompt: "hello"})
	starts := n.starts()
	if len(starts) != 3 {
		t.Fatalf("starts = %d", len(starts))
	}
	var claude, codex, grok cliworker.NodeTurnSpec
	_ = json.Unmarshal(starts[0].body, &claude)
	_ = json.Unmarshal(starts[1].body, &codex)
	_ = json.Unmarshal(starts[2].body, &grok)
	if claude.FallbackSession == "" || claude.FallbackSession == claude.Session {
		t.Fatalf("claude fallback = %q, session = %q", claude.FallbackSession, claude.Session)
	}
	if grok.FallbackSession == "" || grok.FallbackSession == grok.Session {
		t.Fatalf("grok fallback = %q, session = %q", grok.FallbackSession, grok.Session)
	}
	if codex.FallbackSession != "" || strings.Contains(string(starts[1].body), "fallback_session") {
		t.Fatalf("codex was given a fallback: %s", starts[1].body)
	}
}

func TestTheFallbackSessionIsFixedByTheRowAlone(t *testing.T) {
	a := nodeRow{cli: cliworker.Claude, execution: "c1-t1", startedAt: 5}
	b := a
	if fallbackFor(a) != fallbackFor(b) || fallbackFor(a) == "" {
		t.Fatal("the fallback is not a function of the row")
	}
	b.startedAt = 6
	if fallbackFor(a) == fallbackFor(b) {
		t.Fatal("the fallback ignores the row's start")
	}
	b = a
	b.execution = "c1-t1~r2"
	if fallbackFor(a) == fallbackFor(b) {
		t.Fatal("two executions share a fallback")
	}
	a.cli = cliworker.Grok
	if fallbackFor(a) == "" {
		t.Fatal("grok has no fallback")
	}
	a.cli = cliworker.Codex
	if fallbackFor(a) != "" {
		t.Fatal("codex has a fallback")
	}
	a.cli = cliworker.OpenCode
	if fallbackFor(a) != "" {
		t.Fatal("opencode has a fallback")
	}
}

func TestAnAttachAfterAServiceRestartAcceptsTheFallbackSession(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Grok} {
		t.Run(string(cli), func(t *testing.T) { attachAcceptsTheFallbackSession(t, cli) })
	}
}

func attachAcceptsTheFallbackSession(t *testing.T, cli cliworker.CLI) {
	t.Helper()
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, string(cli), cli, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 30*time.Minute)
	row, found, err := e.svc.nodeRowOf(context.Background(), e.owner.id, id)
	if err != nil || !found {
		t.Fatal(err)
	}
	fresh := New(e.db, LocalUnsafe, nil)
	defer fresh.Close()
	turn := fresh.attachedTurn(context.Background(), row)
	events, err := turn.guard.Page(0, cliworker.NodeEventsPage{Events: []cliworker.Event{
		{Seq: 1, Type: cliworker.EventSession, Session: fallbackFor(row)},
		{Seq: 2, Type: cliworker.EventSession, Session: "11111111-1111-4111-8111-111111111111"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Session != fallbackFor(row) {
		t.Fatalf("kept %+v: the derived fallback must be accepted and an arbitrary session dropped", events)
	}
}

func TestAnOfflineComputerEndsTheWaitAtTheBudget(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 30*time.Minute)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.svc.poll = time.Millisecond
	e.stepping(30 * time.Second)
	_, events := e.replay(conv, id)
	if d := lastEvent(events); d.Type != cliworker.EventDone || d.Status != cliworker.StatusFailed || d.Text != backText {
		t.Fatalf("done = %+v", d)
	}
	if e.endKind(id) != "revoked" || !e.owed(id) {
		t.Fatalf("row = %q, owed = %v", e.endKind(id), e.owed(id))
	}
}

func TestTheDeadlineBeatsTheWaitBudget(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 2*time.Minute)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.svc.poll = time.Millisecond
	e.stepping(30 * time.Second)
	e.replay(conv, id)
	if e.endKind(id) != "expired" {
		t.Fatalf("row = %q", e.endKind(id))
	}
}

func TestRemovingTheComputerEndsAWaitAtOnce(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openAt(e.owner.id, conv, n.id, r, id, "boot1", 30*time.Minute)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.svc.poll = 5 * time.Millisecond
	result := make(chan []cliworker.Event, 1)
	go func() {
		_, events := e.replay(conv, id)
		result <- events
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 5 WHERE id = ?`, n.id); err != nil {
		t.Fatal(err)
	}
	select {
	case events := <-result:
		if d := lastEvent(events); d.Status != cliworker.StatusFailed || d.Text != endText("revoked") {
			t.Fatalf("done = %+v", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait did not end when the computer was removed")
	}
}

func TestAPageAfterTheDeadlineIsDiscarded(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	c := e.clock()
	e.svc.afterNodePage = func(done bool) {
		if done {
			c.advance(40 * time.Minute)
		}
	}
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || d.Text != endText("expired") {
		t.Fatalf("done = %+v", d)
	}
	if e.endKind(fmtID(conv, "t1")) != "expired" {
		t.Fatalf("row = %q", e.endKind(fmtID(conv, "t1")))
	}
}

func TestADroppedTunnelResumesWithoutAnotherStart(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.svc.poll = 5 * time.Millisecond
	var dropped atomic.Int32
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/events") || dropped.Add(1) > 2 {
			return false
		}
		conn, _, err := rw.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return true
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusOK || len(n.starts()) != 1 || e.rows() != 1 {
		t.Fatalf("done = %+v, starts = %d, rows = %d", d, len(n.starts()), e.rows())
	}
}

func TestServerTurnPathsAreUnchanged(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	server := e.counting()
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusOK || server.starts.Load() != 1 || e.rows() != 0 {
		t.Fatalf("done = %+v, starts = %d, node rows = %d", d, server.starts.Load(), e.rows())
	}
	if d := lastEvent(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Seq > cliworker.NodeMaxTurnEvents {
		t.Fatalf("a server turn's replay has seq %d", d.Seq)
	}
}

type spyLink struct {
	*fakeLink
	mu    sync.Mutex
	pairs [][2]int64
}

func (s *spyLink) Remote(user, node int64) (*cliworker.Remote, error) {
	s.mu.Lock()
	s.pairs = append(s.pairs, [2]int64{user, node})
	s.mu.Unlock()
	return s.fakeLink.Remote(user, node)
}

func (e *turnEnv) owedRow(user int64, n *realNode, id string, kind string) {
	e.t.Helper()
	r := e.rowOf(user, cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	if user == e.other.id {
		conv = e.conversation(e.other)
	}
	now := time.Now().UnixMilli()
	_, err := e.db.Exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot,
		started_at, deadline_at, tools_nonce, node_boot) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'boot1')`,
		id, id, n.id, user, e.ws, conv, r.id, r.generation, "claude", r.ref.number(), now, now+3600_000, strings.Repeat("n", 24))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE node_turns SET ended_at = started_at + 1, end_kind = ?, done_status = 'failed' WHERE execution = ?`, kind, id); err != nil {
		e.t.Fatal(err)
	}
}

func TestTheReaperStopsWhatIsOwedAndNothingElse(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owedRow(e.owner.id, n, "owed-revoked", "revoked")
	e.owedRow(e.owner.id, n, "owed-stopped", "stopped")
	e.owedRow(e.owner.id, n, "finished", "done")
	e.owedRow(e.owner.id, n, "confirmed", "expired")
	if _, err := e.db.Exec(`UPDATE node_turns SET stop_confirmed_at = 9 WHERE execution = 'confirmed'`); err != nil {
		t.Fatal(err)
	}
	e.openAt(e.owner.id, e.conversation(e.owner), n.id, e.rowOf(e.owner.id, cliworker.Claude, 1), "still-open", "boot1", time.Hour)
	var before int
	if err := e.db.QueryRow(`SELECT count(*) FROM node_turns`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	e.svc.reapStops(context.Background())
	stops := n.stops()
	if len(stops) != 2 {
		t.Fatalf("stops = %v", stops)
	}
	for _, id := range []string{"owed-revoked", "owed-stopped"} {
		if e.owed(id) {
			t.Fatalf("%s still owed after a confirmed stop", id)
		}
	}
	e.svc.reapStops(context.Background())
	if len(n.stops()) != 2 {
		t.Fatalf("a confirmed stop was sent again: %v", n.stops())
	}
	var after int
	if err := e.db.QueryRow(`SELECT count(*) FROM node_turns WHERE end_kind IS NOT NULL`).Scan(&after); err != nil || after != before-1 {
		t.Fatalf("ended rows = %d (%v)", after, err)
	}
}

func TestTheReapersStopThatIsNotOverStaysOwed(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owedRow(e.owner.id, n, "owed", "expired")
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/stop") {
			return false
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"over":false}`))
		return true
	}
	n.mu.Unlock()
	e.svc.reapStops(context.Background())
	if !e.owed("owed") || len(n.stops()) != 1 {
		t.Fatalf("owed = %v, stops = %d", e.owed("owed"), len(n.stops()))
	}
}

func TestTheReaperWaitsForAnOfflineComputer(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owedRow(e.owner.id, n, "owed", "revoked")
	link := e.link()
	link.drop(n.id)
	e.svc.reapStops(context.Background())
	if !e.owed("owed") || len(n.stops()) != 0 {
		t.Fatal("a stop was sent, or forgotten, with the computer away")
	}
	link.set(n.id, n.remote())
	e.svc.reapStops(context.Background())
	if e.owed("owed") || len(n.stops()) != 1 {
		t.Fatalf("owed = %v, stops = %v", e.owed("owed"), n.stops())
	}
}

func TestTheReaperNeverCrossesUsers(t *testing.T) {
	e := newTurnEnv(t)
	mine := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(mine, "claude", cliworker.Claude, 1)
	theirs := e.realNode(e.other.id, clitest.Scenario{})
	e.accountOnNode(theirs, "claude", cliworker.Claude, 1)
	e.owedRow(e.owner.id, mine, "mine", "revoked")
	e.owedRow(e.other.id, theirs, "theirs", "revoked")
	spy := &spyLink{fakeLink: e.link()}
	e.svc.SetNodes(spy)
	e.svc.reapStops(context.Background())
	want := map[[2]int64]bool{{e.owner.id, mine.id}: true, {e.other.id, theirs.id}: true}
	if len(spy.pairs) != 2 {
		t.Fatalf("pairs = %v", spy.pairs)
	}
	for _, p := range spy.pairs {
		if !want[p] {
			t.Fatalf("the link was asked for %v", p)
		}
	}
	if got := mine.stops(); len(got) != 1 || got[0] != "mine" {
		t.Fatalf("my computer was told %v", got)
	}
	if got := theirs.stops(); len(got) != 1 || got[0] != "theirs" {
		t.Fatalf("their computer was told %v", got)
	}
}

func TestAMovedSlotsOldTurnIsStoppedOnTheOldComputer(t *testing.T) {
	e := newTurnEnv(t)
	a := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(a, "claude", cliworker.Claude, 1)
	e.owedRow(e.owner.id, a, "old", "expired")
	b := e.realNode(e.owner.id, clitest.Scenario{})
	expect(e.t, e.owner.patch("claude", map[string]any{"node_id": b.id}), http.StatusOK)
	e.svc.reapStops(context.Background())
	if got := a.stops(); len(got) != 1 || got[0] != "old" || len(b.stops()) != 0 {
		t.Fatalf("a = %v, b = %v", got, b.stops())
	}
}

func TestAStopOwedAfterTheLastGrantIsRemovedIsStillSent(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.openAt(e.owner.id, conv, n.id, r, "granted", "boot1", time.Hour)
	if _, err := e.db.Exec(`DELETE FROM node_workspaces WHERE node_id = ?`, n.id); err != nil {
		t.Fatal(err)
	}
	if e.endKind("granted") != "revoked" || !e.owed("granted") {
		t.Fatalf("row = %q owed = %v", e.endKind("granted"), e.owed("granted"))
	}
	e.svc.reapStops(context.Background())
	if got := n.stops(); len(got) != 1 || got[0] != "granted" {
		t.Fatalf("stops = %v", got)
	}
}

func TestOneFailingComputerIsTriedOncePerPassAndOthersAreServed(t *testing.T) {
	e := newTurnEnv(t)
	bad := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(bad, "claude", cliworker.Claude, 1)
	good := e.realNode(e.other.id, clitest.Scenario{})
	e.accountOnNode(good, "claude", cliworker.Claude, 1)
	for i := range 5 {
		e.owedRow(e.owner.id, bad, "bad"+string(rune('a'+i)), "revoked")
	}
	e.owedRow(e.other.id, good, "good", "revoked")
	bad.mu.Lock()
	bad.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		conn, _, err := rw.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return true
	}
	bad.mu.Unlock()
	e.svc.reapStops(context.Background())
	if len(bad.stops()) != 1 {
		t.Fatalf("a failing computer was sent %d stops in one pass", len(bad.stops()))
	}
	if e.owed("good") {
		t.Fatal("a failing computer starved a healthy one")
	}
}

func TestTheReaperRunsOnItsOwnAndEndsAtClose(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.svc.reapEvery = 5 * time.Millisecond
	e.owedRow(e.owner.id, n, "first", "revoked")
	e.svc.StartStopReaper()
	e.svc.StartStopReaper()
	deadline := time.Now().Add(10 * time.Second)
	for e.owed("first") {
		if time.Now().After(deadline) {
			t.Fatal("the reaper did not stop what was owed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.svc.Close()
	e.owedRow(e.owner.id, n, "second", "revoked")
	time.Sleep(100 * time.Millisecond)
	if !e.owed("second") {
		t.Fatal("the reaper kept running after Close")
	}
}
