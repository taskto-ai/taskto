//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestTheServersGateStillAppliesToAServerPlacement(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	server := e.counting()
	e.svc.mode = Local
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("the computer's turn = %+v", d)
	}
	if server.finds.Load() != 0 || server.starts.Load() != 0 {
		t.Fatalf("the server's worker was asked %d finds and %d starts in a mode that refuses it", server.finds.Load(), server.starts.Load())
	}
	mine := e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t2", CLI: cliworker.Claude, Model: "default", Prompt: "again"}
	if _, err := e.svc.start(context.Background(), p, req, fmtID(conv, "t2"), choice{row: mine}, ""); err == nil || !strings.Contains(err.Error(), "single user") {
		t.Fatalf("a server account started in a mode that refuses it: %v", err)
	}
	if server.starts.Load() != 0 {
		t.Fatal("the server's worker started the turn")
	}
}

func TestAServerTurnWithNoComputerKeepsMainsGateText(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	e.svc.SetNodes(fakeNodes{})
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	conv := e.conversation(e.owner)
	_, events, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(events) == 0 || done(events).Text != "Claude Code is not installed on this server" {
		t.Fatalf("events = %+v body = %s", events, body)
	}
}

func TestStopOfflineEndsEveryRowAndOwesTheStop(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	root, next := fmtID(conv, "t1"), fmtID(conv, "t1")+"-s1"
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, root)
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, next)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	if code, _, body := e.post(conv, "/cli/stop", map[string]string{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", code, body)
	}
	for _, id := range []string{root, next} {
		if ended, kind, _, _ := e.rowState(id); !ended || kind != "stopped" {
			t.Fatalf("%s ended=%v kind=%q", id, ended, kind)
		}
		var confirmed *int64
		if err := e.db.QueryRow(`SELECT stop_confirmed_at FROM node_turns WHERE execution = ?`, id).Scan(&confirmed); err != nil || confirmed != nil {
			t.Fatalf("%s: a stop that was never delivered is marked confirmed: %v %v", id, confirmed, err)
		}
	}
}

func TestAnotherPersonsStopLeavesTheOwnersRowAlone(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	theirs := e.conversation(e.other)
	if code, _, _ := e.post(theirs, "/cli/stop", map[string]string{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	if ended, _, _, _ := e.rowState(id); ended || len(n.requests()) != 0 {
		t.Fatal("another person's stop reached the owner's turn")
	}
}

func TestAStopBeforeTheSendSendsNothing(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.svc.beforeNodeSend = func() { e.svc.markStopped(id) }
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", d)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "stopped" || len(n.requests()) != 0 {
		t.Fatalf("row ended=%v kind=%q requests=%v", ended, kind, n.paths())
	}
}

func TestARevokeBetweenTheRowAndTheSendSendsNothing(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.svc.beforeNodeSend = func() {
		if _, err := e.db.Exec(`DELETE FROM node_workspaces WHERE node_id = ?`, n.id); err != nil {
			t.Error(err)
		}
	}
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || len(n.requests()) != 0 {
		t.Fatalf("done = %+v requests = %v", d, n.paths())
	}
}

func TestASuspectAcknowledgementOwesTheStop(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/turns" {
			return false
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"attached":true}`))
		return true
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v", d)
	}
	var unknown int
	if err := e.db.QueryRow(`SELECT start_unknown FROM node_turns WHERE execution = ?`, id).Scan(&unknown); err != nil || unknown != 1 {
		t.Fatalf("start_unknown = %d, %v", unknown, err)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "failed_start" || n.count(http.MethodPost, "/turns") != 1 {
		t.Fatalf("row ended=%v kind=%q starts=%d", ended, kind, n.count(http.MethodPost, "/turns"))
	}
}

func TestACanceledRequestStillSettlesAStartThatLostItsReply(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	reached := make(chan struct{})
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/turns" {
			return false
		}
		close(reached)
		<-r.Context().Done()
		return true
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		e.postWith(ctx, conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	}()
	<-reached
	cancel()
	<-finished
	var unknown int
	if err := e.db.QueryRow(`SELECT start_unknown FROM node_turns WHERE execution = ?`, id).Scan(&unknown); err != nil || unknown != 1 {
		t.Fatalf("start_unknown = %d, %v", unknown, err)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "failed_start" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestAnExpiredRowEndsEvenWithTheComputerOffline(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.clock().advance(cliworker.DefaultTurnTimeout + time.Minute)
	code, events, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if code != http.StatusOK || len(events) == 0 || !strings.Contains(done(events).Text, "ran out of time") {
		t.Fatalf("replay = %d %s", code, body)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "expired" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestAnEndedRowReplaysWithTheDirectoryGoneAndTheServerCLIMissing(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	body := turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}
	first := done(e.turn(conv, body))
	e.svc.SetNodes(nil)
	again := done(e.turn(conv, body))
	if again.Text != first.Text || again.Status != first.Status {
		t.Fatalf("replay = %+v, first = %+v", again, first)
	}
}

func TestATerminalReplayNeverStartsASuccessor(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owner.connectAccount("claude-2")
	if _, err := e.db.Exec(`UPDATE cli_accounts SET limits = '[{"window":"five_hour","status":"rejected"}]', limits_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339Nano), r.id); err != nil {
		t.Fatal(err)
	}
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	if _, err := e.db.Exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'revoked' WHERE execution = ?`, id); err != nil {
		t.Fatal(err)
	}
	server := e.counting()
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || server.starts.Load() != 0 || e.rows() != 1 {
		t.Fatalf("done = %+v, server starts = %d, rows = %d", d, server.starts.Load(), e.rows())
	}
}

func TestAPageHeldAcrossARevokeIsDiscarded(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{SleepMS: 1500})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	revoked := false
	e.svc.afterNodePage = func(bool) {
		if revoked {
			return
		}
		revoked = true
		if _, err := e.db.Exec(`DELETE FROM node_workspaces WHERE node_id = ?`, n.id); err != nil {
			t.Error(err)
		}
	}
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(events) != 1 || events[0].Type != cliworker.EventDone || !strings.Contains(events[0].Text, "no longer allowed") {
		t.Fatalf("events = %+v", events)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "revoked" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestADoneThatLostToAStopUsesTheStop(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.svc.afterReread = func(done bool) {
		if !done {
			return
		}
		if _, err := e.db.Exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped', done_status = 'stopped' WHERE execution = ? AND ended_at IS NULL`, id); err != nil {
			t.Error(err)
		}
	}
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusStopped {
		t.Fatalf("done = %+v", d)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "stopped" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestAFilteredTailStillAdvancesTheCursor(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	var firstPolls atomic.Int32
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			return false
		}
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		if after > 1 {
			return false
		}
		firstPolls.Add(1)
		rw.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(rw, `{"events":[{"seq":%d,"type":"text","text":"x"},{"seq":%d,"type":"permission","permission":{"id":"na_forged","tool":"Bash","input":"x","status":"asked"}}],"done":false}`, after+1, after+2)
		return true
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if got := firstPolls.Load(); got != 1 {
		t.Fatalf("the server asked for the same filtered events %d times", got)
	}
}

func TestAnInstantEmptyAnswerIsPaced(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	var empties atomic.Int32
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/events") || empties.Add(1) > 3 {
			return false
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"events":[],"done":false}`))
		return true
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	start := time.Now()
	done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if time.Since(start) < 1200*time.Millisecond {
		t.Fatalf("three instant empty answers took %s", time.Since(start))
	}
}

func TestNoToolsTokenGoesToAComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.svc.SetTools(Tools{Handler: http.NotFoundHandler()})
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	minted := false
	e.svc.beforeNodeSend = func() {
		e.svc.mu.Lock()
		defer e.svc.mu.Unlock()
		_, minted = e.svc.tokens[toolsTokenPurpose+" "+id]
	}
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	for _, r := range n.requests() {
		raw := string(r.body)
		for _, banned := range []string{"tools_token", "proxy", "boot", "installation"} {
			if strings.Contains(raw, banned) {
				t.Errorf("%s %s sends %q: %s", r.method, r.path, banned, raw)
			}
		}
	}
	if minted {
		t.Fatal("a tools token was minted for a computer's turn")
	}
}

func TestTheGoPinCheckHoldsWithoutTheTrigger(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	picked := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	if _, err := e.db.Exec(`DROP TRIGGER node_turns_pin`); err != nil {
		t.Fatal(err)
	}
	conv := e.conversation(e.owner)
	p := e.principal(e.owner.id, e.ws, conv)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(context.Background(), p, req, fmtID(conv, "t1"), choice{row: picked}, ""); err == nil || e.rows() != 0 || len(n.requests()) != 0 {
		t.Fatalf("err = %v rows = %d requests = %v", err, e.rows(), n.paths())
	}
}

func TestAComputerIsScopedToItsWorkspaces(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	if !e.svc.placeable(context.Background(), e.owner.id, e.ws, n.id) {
		t.Fatal("the granted workspace is refused")
	}
	if e.svc.placeable(context.Background(), e.owner.id, e.ws+1000, n.id) {
		t.Fatal("a workspace the computer is not granted is accepted")
	}
	p := e.principal(e.owner.id, e.ws+1000, e.conversation(e.owner))
	if c, refusal, _ := e.svc.pick(context.Background(), p, cliworker.Claude); refusal == "" || c.row.id != 0 {
		t.Fatalf("pick = %+v for a workspace the computer does not serve", c)
	}
}

func TestACLIAbsentOnTheComputerIsNotPicked(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.missing = map[cliworker.CLI]bool{cliworker.Claude: true}
	n.mu.Unlock()
	e.svc.health = map[int64]healthEntry{}
	conv := e.conversation(e.owner)
	p := e.principal(e.owner.id, e.ws, conv)
	if c, refusal, _ := e.svc.pick(context.Background(), p, cliworker.Claude); refusal == "" || c.row.id != 0 {
		t.Fatalf("pick = %+v for a CLI the computer lacks", c)
	}
	n.mu.Lock()
	n.missing, n.badHealth = nil, true
	n.mu.Unlock()
	e.svc.health = map[int64]healthEntry{}
	if c, _, _ := e.svc.pick(context.Background(), p, cliworker.Claude); c.row.node != n.id {
		t.Fatal("a computer whose health could not be read was skipped")
	}
	e.link().drop(n.id)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	if c, _, _ := e.svc.pick(context.Background(), p, cliworker.Claude); c.row.node != n.id {
		t.Fatal("an offline computer's account was skipped: the turn would not fail plainly")
	}
}

type outageAnswers struct{ userWorker }

func (outageAnswers) Answer(context.Context, int64, int64, string, bool) error { return ErrNotReady }

func (outageAnswers) Permissions(context.Context, int64, int64) ([]cliworker.PermissionRequest, error) {
	return nil, ErrNotReady
}

func TestAServerOutageDoesNotBlockAComputersQuestion(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	finish := e.askingTurn(n, conv)
	defer finish()
	q := questionOf(t, e, e.owner.id, conv)
	e.svc.worker = outageAnswers{e.svc.worker}
	qs, err := e.svc.Questions(context.Background(), e.owner.id, conv)
	if err != nil || len(qs) != 1 || qs[0].ID != q.ID {
		t.Fatalf("questions = %+v, %v", qs, err)
	}
	if err := e.svc.Answer(context.Background(), e.owner.id, conv, q.ID, true); err != nil {
		t.Fatal(err)
	}
	_ = n
}

func TestAnotherComputerOfTheSameOwnerGetsNothing(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	second := e.realNode(e.owner.id, clitest.Scenario{})
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(second.requests()) != 0 || len(n.requests()) == 0 {
		t.Fatalf("the other computer saw %v", second.paths())
	}
}

func TestOpenRowsEndWhenTheOwnerOrTheConversationGoes(t *testing.T) {
	for name, cut := range map[string]string{
		"the owner is disabled":        `UPDATE users SET disabled_at = '2026-01-01T00:00:00Z' WHERE id = %d`,
		"the conversation is archived": `UPDATE conversations SET archived_at = '2026-01-01T00:00:00Z' WHERE id = %d`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			n := e.realNode(e.owner.id, clitest.Scenario{})
			r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
			conv := e.conversation(e.owner)
			id := fmtID(conv, "t1")
			e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
			target := e.owner.id
			if strings.Contains(cut, "conversations") {
				target = conv
			}
			if _, err := e.db.Exec(strings.Replace(cut, "%d", itoa(target), 1)); err != nil {
				t.Fatal(err)
			}
			events, _, err := e.svc.placed().mustTurn(t, e.owner.id, id).Wait(context.Background(), 0)
			if err != nil || len(events) != 1 || events[0].Status != cliworker.StatusFailed || len(n.requests()) != 0 {
				t.Fatalf("events = %+v, err = %v, requests = %v", events, err, n.paths())
			}
		})
	}
}

func (p placementWorker) mustTurn(t *testing.T, user int64, id string) Turn {
	t.Helper()
	turn, found, err := p.FindTurn(context.Background(), user, id, true)
	if err != nil || !found {
		t.Fatalf("FindTurn = %v, %v", found, err)
	}
	return turn
}

func TestOnlyAnOnlineComputerWithTheCLIIsACandidate(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	link := e.link()
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owner.connectAccount("claude-2")
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	p := e.principal(e.owner.id, e.ws, e.conversation(e.owner))
	keys := func() int {
		c, err := e.svc.candidates(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		return len(c)
	}
	if keys() != 2 {
		t.Fatal("an online computer with the CLI is not a candidate")
	}
	n.mu.Lock()
	n.missing = map[cliworker.CLI]bool{cliworker.Claude: true}
	n.mu.Unlock()
	e.svc.health = map[int64]healthEntry{}
	if keys() != 1 {
		t.Fatal("a computer without the CLI is a candidate")
	}
	n.mu.Lock()
	n.missing = nil
	n.mu.Unlock()
	e.svc.health = map[int64]healthEntry{}
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	if keys() != 1 {
		t.Fatal("an offline computer is a candidate")
	}
	e.svc.SetNodes(link)
	if _, err := e.db.Exec(`DELETE FROM node_workspaces WHERE node_id = ?`, n.id); err != nil {
		t.Fatal(err)
	}
	if keys() != 1 {
		t.Fatal("a computer that serves no workspace is a candidate")
	}
}

func TestAComputerWhoseIdentityChangedEndsTheTurn(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	if _, err := e.db.Exec(`UPDATE nodes SET identity = 'someone-else' WHERE id = ?`, n.id); err != nil {
		t.Fatal(err)
	}
	turn := e.svc.placed().mustTurn(t, e.owner.id, id)
	events, done, err := turn.Wait(context.Background(), 0)
	if err != nil || !done || len(events) != 1 || events[0].Status != cliworker.StatusFailed || len(n.requests()) != 0 {
		t.Fatalf("events = %+v done = %v err = %v requests = %v", events, done, err, n.paths())
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "revoked" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestAServerStartRefusesAnExecutionThatHasAComputerRow(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	mine := e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	server := e.counting()
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(context.Background(), p, req, id, choice{row: mine}, ""); err == nil || server.starts.Load() != 0 {
		t.Fatalf("a server account started an execution that has a computer's row: %v", err)
	}
}

type renamer struct {
	userWorker
	after func()
}

func (r *renamer) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	t, attached, err := r.userWorker.StartTurn(spec)
	r.after()
	return t, attached, err
}

func TestAnUnreadableNodeRecordBlocksANewSegment(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	server := e.counting()
	e.idle()
	e.svc.worker = &renamer{userWorker: e.svc.worker, after: func() {
		if _, err := e.db.Exec(`ALTER TABLE node_turns RENAME TO node_turns_gone`); err != nil {
			t.Error(err)
		}
	}}
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusFailed || d.Text != errNodeRow.Error() {
		t.Fatalf("done = %+v", d)
	}
	if server.starts.Load() != 1 {
		t.Fatalf("the server's worker started %d turns", server.starts.Load())
	}
}

func TestAStopThatIsNotOverStaysOwed(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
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
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	if code, _, _ := e.post(conv, "/cli/stop", map[string]string{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	var confirmed *int64
	if err := e.db.QueryRow(`SELECT stop_confirmed_at FROM node_turns WHERE execution = ?`, id).Scan(&confirmed); err != nil || confirmed != nil {
		t.Fatalf("a stop that was not over is confirmed: %v %v", confirmed, err)
	}
	if n.count(http.MethodPost, "/turns/"+id+"/stop") != 1 {
		t.Fatal("the computer was not told to stop")
	}
}

func TestAForgedSessionIsNotRecorded(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	forged := "22222222-2222-4222-8222-222222222222"
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			return false
		}
		rec := httptest.NewRecorder()
		n.handler.ServeHTTP(rec, r)
		body := rec.Body.String()
		var real string
		if i := strings.Index(body, `"session":"`); i >= 0 {
			real = body[i+len(`"session":"`) : i+len(`"session":"`)+36]
			body = strings.ReplaceAll(body, real, forged)
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(rec.Code)
		_, _ = rw.Write([]byte(body))
		return true
	}
	n.mu.Unlock()
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if got := e.sessionOf(conv, "claude"); got == "" || got == forged {
		t.Fatalf("session = %q", got)
	}
}

func TestAnOpenRowWithNoDirectoryIsFoundAndWaitsForIt(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, fmtID(conv, "t1"))
	e.svc.SetNodes(nil)
	e.svc.poll = 5 * time.Millisecond
	turn, found, err := e.svc.placed().FindTurn(context.Background(), e.owner.id, fmtID(conv, "t1"), true)
	if err != nil || !found {
		t.Fatalf("found = %v, err = %v", found, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := turn.Wait(ctx, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait = %v: a turn whose computer is offline must be held, not failed", err)
	}
	if e.endKind(fmtID(conv, "t1")) != "" {
		t.Fatal("the row ended while its computer was away")
	}
}

func TestAnInsertRefusalSendsTheRefusedText(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	for i := range 3 {
		e.openNodeTurn(e.owner.id, e.ws, e.conversation(e.owner), n.id, r, "full"+string(rune('a'+i)))
	}
	conv := e.conversation(e.owner)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Text != errNodeRefused.Error() {
		t.Fatalf("done = %+v", d)
	}
}

func TestAServerAccountInALocalModeServerKeepsMainsText(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.svc.mode = Local
	server := e.counting()
	conv := e.conversation(e.owner)
	_, events, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(events) == 0 || done(events).Status != cliworker.StatusFailed || done(events).Text != ErrNoBoundary.Error() {
		t.Fatalf("events = %+v body = %s", events, body)
	}
	if server.starts.Load() != 0 || server.finds.Load() != 0 {
		t.Fatal("the server's worker was asked in a mode that refuses it")
	}
}

func TestWaitEndsATurnThatExpiredWhileItWasRead(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	turn := e.svc.placed().mustTurn(t, e.owner.id, id)
	e.clock().advance(cliworker.DefaultTurnTimeout + time.Minute)
	events, done, err := turn.Wait(context.Background(), 0)
	if err != nil || !done || len(events) != 1 || !strings.Contains(events[0].Text, "ran out of time") || n.count(http.MethodGet, "/turns/"+id+"/events") != 0 {
		t.Fatalf("events = %+v done = %v err = %v", events, done, err)
	}
}

func TestAnotherUserNeverFindsAComputersRow(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	if _, found, err := e.svc.placed().FindTurn(context.Background(), e.other.id, id, false); err != nil || found {
		t.Fatalf("another user found the owner's row: %v %v", found, err)
	}
	if err := e.svc.placed().StopTurn(context.Background(), e.other.id, id); err == nil {
		if ended, _, _, _ := e.rowState(id); ended {
			t.Fatal("another user stopped the owner's row")
		}
	}
	if rows, err := e.svc.openNodeTurns(context.Background(), e.other.id, conv); err != nil || len(rows) != 0 {
		t.Fatalf("another user listed the owner's open rows: %v %v", rows, err)
	}
	if n.count(http.MethodPost, "/turns/"+id+"/stop") != 0 {
		t.Fatal("another user's stop reached the owner's computer")
	}
}

func TestTheComputersSessionEventIsRecorded(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	var used int
	if err := e.db.QueryRow(`SELECT used FROM cli_sessions WHERE conversation_id = ? AND account_id = ?`, conv, r.id).Scan(&used); err != nil || used != 2 {
		t.Fatalf("used = %d, %v: the computer's session event was not recorded", used, err)
	}
}

func (e *turnEnv) hideNodeTurns() func() {
	e.t.Helper()
	if _, err := e.db.Exec(`ALTER TABLE node_turns RENAME TO node_turns_hidden`); err != nil {
		e.t.Fatal(err)
	}
	return func() {
		if _, err := e.db.Exec(`ALTER TABLE node_turns_hidden RENAME TO node_turns`); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestAPageIsNotSkippedWhenItsRowReadFailed(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{SleepMS: 300})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	spec := nspecFor(e, conv, id)
	if _, err := n.remote().StartNodeTurn(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	turn := e.svc.placed().mustTurn(t, e.owner.id, id)
	var restore func()
	e.svc.afterNodePage = func(bool) {
		if restore == nil {
			restore = e.hideNodeTurns()
		}
	}
	if _, _, err := turn.Wait(context.Background(), 0); err == nil {
		t.Fatal("a failed row read did not fail the wait")
	}
	restore()
	e.svc.afterNodePage = nil
	events, _, err := turn.Wait(context.Background(), 0)
	if err != nil || len(events) == 0 || events[0].Seq != 2 {
		t.Fatalf("events = %+v, %v: the page the failed read discarded was skipped", events, err)
	}
}

func nspecFor(e *turnEnv, conv int64, id string) cliworker.NodeTurnSpec {
	return cliworker.NodeTurnSpec{ID: id, User: e.owner.id, Identity: e.identity(e.owner.id), CLI: cliworker.Claude, Conversation: conv, Prompt: "hi", TTLMillis: 60000,
		Session: "00000000-0000-4000-8000-000000000042"}
}

func TestADonePageAfterTheDeadlineIsNotACompletion(t *testing.T) {
	e := newTurnEnv(t)
	clock := e.clock()
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.svc.afterNodePage = func(done bool) {
		if done {
			clock.advance(cliworker.DefaultTurnTimeout + time.Minute)
		}
	}
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "ran out of time") {
		t.Fatalf("done = %+v", d)
	}
	if ended, kind, _, _ := e.rowState(fmtID(conv, "t1")); !ended || kind != "expired" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestAFailedCompletionWriteIsNotALostRace(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	if _, err := n.remote().StartNodeTurn(context.Background(), nspecFor(e, conv, id)); err != nil {
		t.Fatal(err)
	}
	turn := e.svc.placed().mustTurn(t, e.owner.id, id)
	var restore func()
	e.svc.afterReread = func(done bool) {
		if done && restore == nil {
			if _, err := e.db.Exec(`CREATE TRIGGER refuse_end BEFORE UPDATE ON node_turns BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
				t.Error(err)
			}
			restore = func() { _, _ = e.db.Exec(`DROP TRIGGER refuse_end`) }
		}
	}
	var last cliworker.Event
	after := 0
	for tries := 0; tries < 20; tries++ {
		events, finished, err := turn.Wait(context.Background(), after)
		if err != nil {
			restore()
			continue
		}
		for _, ev := range events {
			after, last = ev.Seq, ev
		}
		if finished {
			break
		}
	}
	if last.Type != cliworker.EventDone || last.Status != cliworker.StatusOK {
		t.Fatalf("last = %+v: the turn's own done was lost to a failed write", last)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "done" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestOverdueRowsDoNotCountAgainstTheThreeTurnLimit(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	old := make([]string, 3)
	for i := range old {
		old[i] = fmtID(e.conversation(e.owner), "old")
		e.openNodeTurn(e.owner.id, e.ws, e.conversation(e.owner), n.id, r, old[i])
	}
	e.clock().advance(cliworker.DefaultTurnTimeout + time.Minute)
	conv := e.conversation(e.owner)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	for _, id := range old {
		if ended, kind, _, _ := e.rowState(id); !ended || kind != "expired" {
			t.Fatalf("%s ended=%v kind=%q", id, ended, kind)
		}
	}
}

func TestAStartWhoseTimeRanOutBeforeTheSendSendsNothing(t *testing.T) {
	e := newTurnEnv(t)
	clock := e.clock()
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.svc.beforeNodeSend = func() { clock.advance(cliworker.DefaultTurnTimeout + time.Minute) }
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || n.count(http.MethodPost, "/turns") != 0 {
		t.Fatalf("done = %+v starts = %d", d, n.count(http.MethodPost, "/turns"))
	}
	if ended, kind, _, _ := e.rowState(fmtID(conv, "t1")); !ended || kind != "expired" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestAServerAccountIsNoCandidateWhereTheServerRefusesIt(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "codex", cliworker.Codex, 1)
	e.owner.connect(cliworker.Claude)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	e.svc.mode = Local
	p := e.principal(e.owner.id, e.ws, e.conversation(e.owner))
	cands, err := e.svc.candidates(context.Background(), p)
	if err != nil || len(cands) != 1 || cands[0].row.node != n.id {
		t.Fatalf("candidates = %+v, %v", cands, err)
	}
}

func TestTheGateFollowsTheAccountTheTurnMovesTo(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	if _, err := e.db.Exec(`UPDATE cli_accounts SET limits = '[{"window":"five_hour","status":"rejected"}]', limits_at = ? WHERE user_id = ?`, time.Now().UTC().Format(time.RFC3339Nano), e.owner.id); err != nil {
		t.Fatal(err)
	}
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude-2"}, {"account": "claude"}}})
	conv := e.conversation(e.owner)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK || d.Text != "echo: hello" {
		t.Fatalf("done = %+v", d)
	}
}

type failingFind struct {
	userWorker
	id string
}

func (f failingFind) FindTurn(user int64, id string) (Turn, bool, error) {
	if id == f.id {
		return nil, false, ErrNotReady
	}
	return f.userWorker.FindTurn(user, id)
}

func TestAStopKeepsGoingWhenOneSegmentCannotBeLookedUp(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	root, next := fmtID(conv, "t1"), fmtID(conv, "t1")+"-s1"
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, next)
	e.idle()
	e.svc.worker = failingFind{userWorker: e.svc.worker, id: root}
	code, _, _ := e.post(conv, "/cli/stop", map[string]string{"turn": "t1"})
	if code == http.StatusNoContent {
		t.Fatal("a failed lookup was reported as a stop")
	}
	if ended, kind, _, _ := e.rowState(next); !ended || kind != "stopped" {
		t.Fatalf("the computer's segment ended=%v kind=%q", ended, kind)
	}
}
