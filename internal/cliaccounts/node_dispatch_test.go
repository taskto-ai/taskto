//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type lossFixture struct {
	e       *turnEnv
	n       *realNode
	account row
	conv    int64
	conv2   int64
	ws2     int64
	node2   int64
}

func newLossFixture(t *testing.T, scenario clitest.Scenario) *lossFixture {
	t.Helper()
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, scenario)
	acct := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	f := &lossFixture{e: e, n: n, account: acct, conv: e.conversation(e.owner)}
	f.extras()
	return f
}

func (f *lossFixture) extras() {
	f.e.t.Helper()
	f.conv2 = f.e.conversation(f.e.owner)
	f.ws2 = f.e.secondWorkspace(f.e.owner)
	if _, err := f.e.db.Exec(`INSERT INTO node_workspaces (node_id, workspace_id, user_id) VALUES (?, ?, ?)`, f.n.id, f.ws2, f.e.owner.id); err != nil {
		f.e.t.Fatal(err)
	}
	f.node2 = f.e.addNode(f.e.owner.id, f.e.ws, "Desktop")
}

func (f *lossFixture) exec(query string, args ...any) {
	f.e.t.Helper()
	if _, err := f.e.db.Exec(query, args...); err != nil {
		f.e.t.Fatal(err)
	}
}

func (f *lossFixture) withoutForeignKeys(query string, args ...any) {
	f.e.t.Helper()
	ctx := context.Background()
	conn, err := f.e.db.Conn(ctx)
	if err != nil {
		f.e.t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		f.e.t.Fatal(err)
	}
	_, execErr := conn.ExecContext(ctx, query, args...)
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		f.e.t.Fatal(err)
	}
	if execErr != nil {
		f.e.t.Fatal(execErr)
	}
}

func (f *lossFixture) dropTriggers(names ...string) {
	f.e.t.Helper()
	for _, name := range names {
		f.exec(`DROP TRIGGER ` + name)
	}
}

type loss struct {
	name     string
	triggers []string
	apply    func(f *lossFixture, bare bool)
}

var losses = []loss{
	{"the computer is revoked", []string{"node_turns_end_node_removed"}, func(f *lossFixture, _ bool) {
		f.exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, f.n.id)
	}},
	{"the person is removed from the workspace", []string{"node_turns_end_workspace_lost"}, func(f *lossFixture, bare bool) {
		if bare {
			f.withoutForeignKeys(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, f.e.ws, f.e.owner.id)
			return
		}
		f.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, f.e.ws, f.e.owner.id)
	}},
	{"the person is disabled", []string{"node_turns_end_user_disabled"}, func(f *lossFixture, _ bool) {
		f.exec(`UPDATE users SET disabled_at = datetime('now') WHERE id = ?`, f.e.owner.id)
	}},
	{"the person's deletion is requested", []string{"node_turns_end_user_deleting"}, func(f *lossFixture, _ bool) {
		f.exec(`INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (?, datetime('now'), datetime('now', '+30 days'))`, f.e.owner.id)
	}},
	{"the workspace's switch goes off", []string{"workspaces_nodes_off", "node_turns_end_workspace_lost"}, func(f *lossFixture, bare bool) {
		f.exec(`UPDATE workspaces SET nodes = 'off' WHERE id = ?`, f.e.ws)
	}},
	{"the computer loses the grant of that workspace and keeps another", []string{"node_turns_end_workspace_lost"}, func(f *lossFixture, _ bool) {
		f.exec(`DELETE FROM node_workspaces WHERE node_id = ? AND workspace_id = ?`, f.n.id, f.e.ws)
	}},
	{"the grant is moved to another workspace", []string{"node_turns_end_workspace_lost"}, func(f *lossFixture, _ bool) {
		f.exec(`DELETE FROM node_workspaces WHERE node_id = ? AND workspace_id = ?`, f.n.id, f.ws2)
		f.exec(`UPDATE node_workspaces SET workspace_id = ? WHERE node_id = ? AND workspace_id = ?`, f.ws2, f.n.id, f.e.ws)
	}},
	{"the person's identity changes", nil, func(f *lossFixture, _ bool) {
		f.exec(`UPDATE nodes SET identity = 'someone-else' WHERE id = ?`, f.n.id)
	}},
	{"the account is removed", []string{"node_turns_end_account_removed"}, func(f *lossFixture, _ bool) {
		f.exec(`DELETE FROM cli_accounts WHERE id = ?`, f.account.id)
	}},
	{"the account moves to another computer with its generation kept", []string{"cli_accounts_new_generation_on_move", "node_turns_end_account_moved"}, func(f *lossFixture, _ bool) {
		f.exec(`UPDATE cli_accounts SET node_id = ? WHERE id = ?`, f.node2, f.account.id)
	}},
	{"the conversation is archived", []string{"node_turns_end_conversation_archived"}, func(f *lossFixture, _ bool) {
		f.exec(`UPDATE conversations SET archived_at = datetime('now') WHERE id = ?`, f.conv)
	}},
	{"the computer's pairing is cleared", nil, func(f *lossFixture, _ bool) {
		f.exec(`UPDATE nodes SET confirmed_at = NULL WHERE id = ?`, f.n.id)
	}},
	{"the conversation is replaced by another person's with the same ID", []string{"node_turns_end_conversation_deleted"}, func(f *lossFixture, _ bool) {
		var agent int64
		if err := f.e.db.QueryRow(`SELECT agent_id FROM conversations WHERE id = ?`, f.conv).Scan(&agent); err != nil {
			f.e.t.Fatal(err)
		}
		f.exec(`DELETE FROM search_conversation_revisions WHERE conversation_id = ?`, f.conv)
		f.exec(`DELETE FROM conversation_private_reads WHERE conversation_id = ?`, f.conv)
		f.exec(`DROP TRIGGER conversations_keep_purged_id`)
		f.withoutForeignKeys(`DELETE FROM conversations WHERE id = ?`, f.conv)
		f.exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (?, ?, ?, ?)`, f.conv, f.e.ws, f.e.other.id, agent)
	}},
}

func eachLoss(t *testing.T, scenario clitest.Scenario, run func(t *testing.T, f *lossFixture, l loss, bare bool)) {
	t.Helper()
	for _, l := range losses {
		for _, bare := range []bool{false, true} {
			if bare && len(l.triggers) == 0 {
				continue
			}
			name := l.name + ", the schema's triggers end the turn"
			if bare {
				name = l.name + ", only the dispatch check stands"
			}
			t.Run(name, func(t *testing.T) {
				f := newLossFixture(t, scenario)
				if bare {
					f.dropTriggers(l.triggers...)
				}
				run(t, f, l, bare)
			})
		}
	}
}

func (f *lossFixture) openRows() int {
	f.e.t.Helper()
	var n int
	if err := f.e.db.QueryRow(`SELECT count(*) FROM node_turns WHERE ended_at IS NULL`).Scan(&n); err != nil {
		f.e.t.Fatal(err)
	}
	return n
}

func TestNoTurnStartReachesAComputerAfterALossBetweenTheRowAndTheSend(t *testing.T) {
	eachLoss(t, clitest.Scenario{}, func(t *testing.T, f *lossFixture, l loss, bare bool) {
		f.e.svc.beforeNodeSend = func() { l.apply(f, bare) }
		id := fmtID(f.conv, "t1")
		d := done(f.e.turn(f.conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
		if d.Status != cliworker.StatusFailed {
			t.Fatalf("done = %+v", d)
		}
		if got := f.n.paths(); len(got) != 0 {
			t.Fatalf("the computer was sent %v after the loss", got)
		}
		if kind := f.e.endKind(id); kind != "revoked" {
			t.Fatalf("the refused start's row ended as %q", kind)
		}
		if f.openRows() != 0 {
			t.Fatal("the refused start left an open row that counts against the computer")
		}
	})
}

var askingScenario = clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}}

func answerAfterLoss(t *testing.T, f *lossFixture, l loss, bare, whileSending bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		f.e.postWith(ctx, f.conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	}()
	q := questionOf(t, f.e, f.e.owner.id, f.conv)
	asked := f.n.count(http.MethodGet, "/permissions")
	if whileSending {
		f.e.svc.beforeNodeAnswer = func() { l.apply(f, bare) }
	} else {
		l.apply(f, bare)
	}
	if err := f.e.svc.Answer(context.Background(), f.e.owner.id, f.conv, q.ID, true); err == nil {
		t.Fatal("an answer was accepted after the loss")
	}
	if got := f.n.count(http.MethodPost, "/permissions/answer"); got != 0 {
		t.Fatalf("%d answers reached the computer after the loss", got)
	}
	if !whileSending && f.n.count(http.MethodGet, "/permissions") != asked {
		t.Fatal("the computer was asked for its questions after the loss")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("the turn did not end")
	}
}

func TestNoAnswerReachesAComputerAfterALossBetweenTheQuestionAndTheAnswer(t *testing.T) {
	eachLoss(t, askingScenario, func(t *testing.T, f *lossFixture, l loss, bare bool) { answerAfterLoss(t, f, l, bare, false) })
}

func TestNoAnswerReachesAComputerAfterALossBetweenListingAndSending(t *testing.T) {
	eachLoss(t, askingScenario, func(t *testing.T, f *lossFixture, l loss, bare bool) { answerAfterLoss(t, f, l, bare, true) })
}

func TestNoQuestionIsAskedOfAComputerAfterALoss(t *testing.T) {
	eachLoss(t, clitest.Scenario{}, func(t *testing.T, f *lossFixture, l loss, bare bool) {
		id := fmtID(f.conv, "t1")
		f.e.openNodeTurn(f.e.owner.id, f.e.ws, f.conv, f.n.id, f.account, id)
		l.apply(f, bare)
		if qs, err := f.e.svc.Questions(context.Background(), f.e.owner.id, f.conv); err != nil || len(qs) != 0 {
			t.Fatalf("questions = %v, err = %v", qs, err)
		}
		if bare && f.e.endKind(id) != "" {
			t.Fatalf("listing questions ended the row as %q", f.e.endKind(id))
		}
		if got := f.n.count(http.MethodGet, "/permissions"); got != 0 {
			t.Fatalf("the computer was asked for its questions %d times after the loss", got)
		}
	})
}

func TestNoEventsAreReadFromAComputerAfterALossAndTheRowEnds(t *testing.T) {
	eachLoss(t, clitest.Scenario{}, func(t *testing.T, f *lossFixture, l loss, bare bool) {
		id := fmtID(f.conv, "t1")
		f.e.openNodeTurn(f.e.owner.id, f.e.ws, f.conv, f.n.id, f.account, id)
		turn := f.e.svc.placed().mustTurn(t, f.e.owner.id, id)
		l.apply(f, bare)
		events, finished, err := turn.Wait(context.Background(), 0)
		if err != nil || !finished || len(events) != 1 || events[0].Status != cliworker.StatusFailed {
			t.Fatalf("events = %+v finished = %v err = %v", events, finished, err)
		}
		if got := f.n.paths(); len(got) != 0 {
			t.Fatalf("the computer was sent %v after the loss", got)
		}
		if kind := f.e.endKind(id); kind != "revoked" {
			t.Fatalf("the row ended as %q", kind)
		}
		if f.openRows() != 0 {
			t.Fatal("the row still counts against the computer")
		}
	})
}

func TestNoToolCallRunsAfterALossBetweenAdmissionAndDispatch(t *testing.T) {
	for _, l := range losses {
		for _, bare := range []bool{false, true} {
			if bare && len(l.triggers) == 0 {
				continue
			}
			t.Run(l.name+strings.Repeat(", only the dispatch check stands", btoi(bare)), func(t *testing.T) {
				c := newComputerTools(t)
				f := &lossFixture{e: c.turnEnv, n: c.n, account: c.acct, conv: c.conv}
				f.extras()
				if bare {
					f.dropTriggers(l.triggers...)
				}
				admit := c.admit(c.token, c.n.id)
				if !ran(c.post(admit, listSpacesCall())) {
					t.Fatal("a live turn's call did not run")
				}
				l.apply(f, bare)
				if w := c.post(admit, listSpacesCall()); ran(w) {
					t.Fatalf("a call after the loss ran: %s", w.Body)
				}
				if _, err := c.svc.NodeTools(context.Background(), c.n.id, c.token); err == nil {
					t.Fatal("the token is still accepted at the route")
				}
			})
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestALossOfAnotherPersonOrWorkspaceOrComputerLeavesTheDispatchAlone(t *testing.T) {
	f := newLossFixture(t, clitest.Scenario{})
	e := f.e
	otherNode := e.realNode(e.other.id, clitest.Scenario{})
	otherAccount := e.accountOnNode(otherNode, "claude", cliworker.Claude, 1)
	otherConv := e.conversation(e.other)
	mine, theirs := fmtID(f.conv, "t1"), fmtID(otherConv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, f.conv, f.n.id, f.account, mine)
	e.openNodeTurn(e.other.id, e.ws, otherConv, otherNode.id, otherAccount, theirs)
	live := func(execution string) bool {
		t.Helper()
		r, err := e.svc.nodeRowByExecution(context.Background(), execution)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := e.svc.dispatchable(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !live(mine) || !live(theirs) {
		t.Fatal("open turns are not dispatchable")
	}
	f.exec(`DELETE FROM node_workspaces WHERE node_id = ? AND workspace_id = ?`, f.n.id, f.ws2)
	if !live(mine) {
		t.Fatal("losing the grant of another workspace stopped this workspace's turn")
	}
	f.exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, f.node2)
	if !live(mine) || !live(theirs) {
		t.Fatal("revoking another computer of the same person stopped a turn")
	}
	f.exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, f.n.id)
	if live(mine) {
		t.Fatal("a revoked computer's turn is still dispatchable")
	}
	if !live(theirs) {
		t.Fatal("revoking one person's computer stopped another person's turn")
	}
	if e.endKind(theirs) != "" || e.endKind(mine) != "revoked" {
		t.Fatalf("rows ended as %q and %q", e.endKind(mine), e.endKind(theirs))
	}
}

func TestARefusedDispatchKeepsAnEstablishedEndAndNeverTouchesALiveTurn(t *testing.T) {
	f := newLossFixture(t, clitest.Scenario{})
	e := f.e
	stopped, live := fmtID(f.conv, "t1"), fmtID(f.conv, "t2")
	e.openNodeTurn(e.owner.id, e.ws, f.conv, f.n.id, f.account, stopped)
	e.openNodeTurn(e.owner.id, e.ws, f.conv, f.n.id, f.account, live)
	f.exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped' WHERE execution = ?`, stopped)
	read := func(execution string) nodeRow {
		r, err := e.svc.nodeRowByExecution(context.Background(), execution)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if ok, err := e.svc.dispatchable(context.Background(), read(stopped)); err != nil || ok {
		t.Fatalf("an ended turn is dispatchable: %v %v", ok, err)
	}
	if kind := e.endKind(stopped); kind != "stopped" {
		t.Fatalf("an established end became %q", kind)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := e.svc.dispatchable(cancelled, read(live)); err == nil || ok {
		t.Fatalf("a failed read dispatched: %v %v", ok, err)
	}
	if e.endKind(live) != "" {
		t.Fatal("a failed read ended a live turn")
	}
	clock := &testClock{t: time.Now().Add(cliworker.DefaultTurnTimeout + time.Minute)}
	e.svc.clock = clock.now
	if ok, err := e.svc.dispatchable(context.Background(), read(live)); err != nil || ok {
		t.Fatalf("a turn past its deadline is dispatchable: %v %v", ok, err)
	}
	if kind := e.endKind(live); kind != "expired" {
		t.Fatalf("a turn past its deadline ended as %q", kind)
	}
}

func TestAWaitOnATurnThatCannotBeEndedPausesInsteadOfSpinning(t *testing.T) {
	f := newLossFixture(t, clitest.Scenario{})
	e := f.e
	id := fmtID(f.conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, f.conv, f.n.id, f.account, id)
	turn := e.svc.placed().mustTurn(t, e.owner.id, id)
	f.dropTriggers("workspaces_nodes_off", "node_turns_end_workspace_lost")
	f.exec(`CREATE TRIGGER block_node_turn_updates BEFORE UPDATE ON node_turns BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
	f.exec(`UPDATE workspaces SET nodes = 'off' WHERE id = ?`, e.ws)
	var calls atomic.Int64
	e.svc.clock = func() time.Time {
		calls.Add(1)
		return time.Now()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	if _, _, err := turn.Wait(ctx, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait = %v", err)
	}
	if got := calls.Load(); got > 200 {
		t.Fatalf("the wait read the clock %d times in 1.2 s: it spun", got)
	}
	if len(f.n.paths()) != 0 {
		t.Fatalf("the computer was sent %v", f.n.paths())
	}
}

func TestAStartWhoseDispatchCheckCannotBeReadSendsNothingAndLeavesNoOpenRow(t *testing.T) {
	f := newLossFixture(t, clitest.Scenario{})
	f.e.svc.beforeNodeSend = func() { f.exec(`DROP VIEW node_turn_live`) }
	id := fmtID(f.conv, "t1")
	d := done(f.e.turn(f.conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v", d)
	}
	if got := f.n.paths(); len(got) != 0 {
		t.Fatalf("the computer was sent %v", got)
	}
	if kind := f.e.endKind(id); kind != "failed_start" {
		t.Fatalf("the row ended as %q", kind)
	}
	if f.openRows() != 0 {
		t.Fatal("the refused start left an open row")
	}
}

func TestAnEndedComputerTurnKeepsAnExpiredApproval(t *testing.T) {
	f := newLossFixture(t, clitest.Scenario{})
	e := f.e
	id := fmtID(f.conv, "expired")
	e.openNodeTurn(e.owner.id, e.ws, f.conv, f.n.id, f.account, id)
	if ok, err := e.svc.endNodeTurn(t.Context(), id, nodeEnd{kind: "done", status: cliworker.StatusOK, approvalExpired: true}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	row, err := e.svc.nodeRowByExecution(t.Context(), id)
	if err != nil || !endedEvent(row).ApprovalExpired {
		t.Fatal(row, err)
	}
	if _, err = e.db.Exec("UPDATE node_turns SET approval_expired=0 WHERE execution=?", id); err == nil {
		t.Fatal("changed a settled turn")
	}
}
