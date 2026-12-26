//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
)

func (l *fakeLink) drop(node int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.remotes, node)
}

func (e *turnEnv) rowState(execution string) (ended bool, kind, status, text string) {
	e.t.Helper()
	var at sql.NullInt64
	var k, s, x sql.NullString
	if err := e.db.QueryRow(`SELECT ended_at, end_kind, done_status, done_text FROM node_turns WHERE execution = ?`, execution).Scan(&at, &k, &s, &x); err != nil {
		e.t.Fatal(err)
	}
	return at.Valid, k.String, s.String, x.String
}

func (e *turnEnv) rows() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM node_turns`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestAComputerTurnNeedsNoServerCLI(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK || d.Text != "echo: hello" {
		t.Fatalf("done = %+v", d)
	}
}

func TestNoDirectoryNoComputerRuns(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.svc.SetNodes(nil)
	conv := e.conversation(e.owner)
	_, events, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(events) == 0 || !strings.Contains(done(events).Text, "is not installed on this server") {
		t.Fatalf("events = %+v body = %s", events, body)
	}
	if len(n.requests()) != 0 || e.rows() != 0 {
		t.Fatalf("a computer was used with no node directory: %v, %d rows", n.paths(), e.rows())
	}
}

func TestASecondTurnResumesTheComputersSession(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	session := e.sessionOf(conv, "claude")
	if session == "" {
		t.Fatal("no session recorded for the computer's account")
	}
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "again"})); !strings.Contains(d.Text, "turn 2 of this session") {
		t.Fatalf("second turn = %+v", d)
	}
	calls := clitest.Calls(t, n.dirs[cliworker.Claude].Config(cliworker.Claude))
	if len(calls) != 2 || !contains(calls[0].Args, "--session-id", session) || !contains(calls[1].Args, "--resume", session) {
		t.Fatalf("calls = %+v", calls)
	}
	if len(clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude))) != 0 {
		t.Fatal("the server's own CLI ran")
	}
}

func TestAPausedComputerFailsTheTurnPlainlyAndLeavesNoneOpen(t *testing.T) {
	for hold, refusal := range map[nodeactivity.Hold]error{nodeactivity.Paused: cliworker.ErrHeld, nodeactivity.UnsafeAccount: cliworker.ErrUnsafeAccount} {
		t.Run(string(hold), func(t *testing.T) { failsTheTurnPlainly(t, hold, refusal) })
	}
}

func failsTheTurnPlainly(t *testing.T, hold nodeactivity.Hold, refusal error) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	server := e.counting()
	n.hold.Store(hold)
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || d.Text != refusal.Error() {
		t.Fatalf("done = %+v", d)
	}
	var open int
	if err := e.db.QueryRow(`SELECT count(*) FROM node_turns WHERE ended_at IS NULL`).Scan(&open); err != nil || open != 0 || server.starts.Load() != 0 {
		t.Fatalf("%d turns are open, %d ran on the server, %v", open, server.starts.Load(), err)
	}
	n.hold.Store(nodeactivity.Free)
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("after the resume: %+v", d)
	}
}

func TestOfflineComputerFailsThePickedTurn(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	server := e.counting()
	e.link().drop(n.id)
	fakeOffline := fakeNodes{n.id: false}
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeOffline, link: e.link()})
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || d.Text != ErrNodeOffline.Error() {
		t.Fatalf("done = %+v", d)
	}
	if e.rows() != 0 || len(n.requests()) != 0 {
		t.Fatalf("an offline computer left %d rows and requests %v", e.rows(), n.paths())
	}
	if server.starts.Load() != 0 {
		t.Fatal("the turn ran on the server's worker")
	}
}

func TestAnOfflineComputerTellsTheJobsWhoseContinuationTurnFailed(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.link().drop(n.id)
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{n.id: false}, link: e.link()})
	var users, convs []int64
	e.svc.SetNodeOfflineHook(func(_ context.Context, user, conversation int64) {
		users, convs = append(users, user), append(convs, conversation)
	})
	conv := e.conversation(e.owner)
	done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if len(users) != 1 || users[0] != e.owner.id || convs[0] != conv {
		t.Fatalf("the hook saw users %v conversations %v", users, convs)
	}
}

type offlineLink struct {
	fakeNodes
	link *fakeLink
}

func (o *offlineLink) Remote(user, node int64) (*cliworker.Remote, error) {
	return nil, ErrNodeOffline
}

func switchedComputerEnv(t *testing.T, computerOnline bool) (*turnEnv, *realNode, int64, *counted) {
	t.Helper()
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owner.connectAccount("claude-2")
	server := e.counting()
	if !computerOnline {
		e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	}
	conv := e.conversation(e.owner)
	return e, n, conv, server
}

func (e *turnEnv) queue(handles ...string) {
	e.t.Helper()
	var q []map[string]any
	for _, h := range handles {
		q = append(q, map[string]any{"account": h})
	}
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": q})
}

func TestSwitchingMovesPastAnOfflineComputer(t *testing.T) {
	e, n, conv, server := switchedComputerEnv(t, false)
	e.queue("claude", "claude-2")
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	notice := ""
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice {
			notice = ev.Text
		}
	}
	if !strings.Contains(notice, "is offline: this turn runs on") {
		t.Fatalf("notice = %q", notice)
	}
	if server.starts.Load() != 1 || len(n.requests()) != 0 || e.rows() != 0 {
		t.Fatalf("starts = %d requests = %d rows = %d", server.starts.Load(), len(n.requests()), e.rows())
	}
}

func TestSwitchingOffDoesNotMoveAndNeverFallsBack(t *testing.T) {
	e, n, conv, server := switchedComputerEnv(t, false)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || d.Text != ErrNodeOffline.Error() {
		t.Fatalf("done = %+v", d)
	}
	if server.starts.Load() != 0 || len(n.requests()) != 0 {
		t.Fatal("a turn of a computer's account ran somewhere else")
	}
}

func TestSwitchingOnlyMovesToAnOnlineComputer(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "codex", cliworker.Codex, 1)
	e.owner.connect(cliworker.Claude)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	server := e.counting()
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	if d := done(events); d.Status != cliworker.StatusOK || !strings.HasPrefix(d.Text, "echo: ") {
		t.Fatalf("done = %+v", d)
	}
	if n.count(http.MethodPost, "/turns") == 0 || server.starts.Load() != 1 {
		t.Fatalf("computer starts = %d, server starts = %d", n.count(http.MethodPost, "/turns"), server.starts.Load())
	}
	if ended, kind, _, _ := e.rowState(fmtID(conv, "t1") + "-s1"); !ended || kind != "done" {
		t.Fatalf("the switched segment's row: ended=%v kind=%q", ended, kind)
	}
}

func TestAChainLookupOnAnOfflineComputerEndsTheReply(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	computer := e.accountOnNode(n, "codex", cliworker.Codex, 1)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	conv := e.conversation(e.owner)
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, computer, fmtID(conv, "t1")+"-s1")
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.svc.poll = time.Millisecond
	e.stepping(30 * time.Second)
	server := e.counting()
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusFailed || d.Text != backText {
		t.Fatalf("done = %+v", d)
	}
	if server.starts.Load() != 1 {
		t.Fatalf("the server's worker started %d turns: a segment on an offline computer was read as absent", server.starts.Load())
	}
}

func TestTheRowExistsWhenTheNodeSeesTheStart(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	type seen struct {
		rows            int
		deadline, start int64
		generation      int64
	}
	got := make(chan seen, 1)
	n.mu.Lock()
	n.enter = func(r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/turns" {
			return
		}
		var s seen
		_ = e.db.QueryRow(`SELECT count(*), coalesce(max(deadline_at), 0), coalesce(max(started_at), 0), coalesce(max(generation), 0) FROM node_turns WHERE execution = ? AND ended_at IS NULL`, id).
			Scan(&s.rows, &s.deadline, &s.start, &s.generation)
		select {
		case got <- s:
		default:
		}
	}
	n.mu.Unlock()
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	var s seen
	select {
	case s = <-got:
	default:
		t.Fatal("the node never saw the start")
	}
	if s.rows != 1 || s.generation != r.generation || s.deadline-s.start != cliworker.DefaultTurnTimeout.Milliseconds() {
		t.Fatalf("the node saw %+v", s)
	}
}

func TestNoLinkWritesNoRowAndSendsNothing(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.svc.SetNodes(fakeNodes{n.id: true})
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || e.rows() != 0 || len(n.requests()) != 0 {
		t.Fatalf("done = %+v rows = %d requests = %d", d, e.rows(), len(n.requests()))
	}
}

func TestThreeOpenTurnsSendNothingMore(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	for i := range 3 {
		e.openNodeTurn(e.owner.id, e.ws, e.conversation(e.owner), n.id, r, "held"+string(rune('a'+i)))
	}
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || n.count(http.MethodPost, "/turns") != 0 {
		t.Fatalf("done = %+v, starts = %d", d, n.count(http.MethodPost, "/turns"))
	}
}

func TestTheTTLIsTheRowsRemainingTime(t *testing.T) {
	e := newTurnEnv(t)
	clock := e.clock()
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.svc.beforeNodeSend = func() { clock.advance(time.Minute) }
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	for _, r := range n.requests() {
		if r.method == http.MethodPost && r.path == "/turns" {
			var spec cliworker.NodeTurnSpec
			if err := json.Unmarshal(r.body, &spec); err != nil || spec.TTLMillis != (cliworker.DefaultTurnTimeout-time.Minute).Milliseconds() {
				t.Fatalf("ttl = %d, %v", spec.TTLMillis, err)
			}
			return
		}
	}
	t.Fatal("no start request")
}

func TestTheComputerGetsOnlyTheContract(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	identity := e.identity(e.owner.id)
	for _, r := range n.requests() {
		if r.path == "/health" {
			continue
		}
		if got := r.header.Values("X-Taskto-Identity"); len(got) != 1 || got[0] != identity {
			t.Errorf("%s %s identity header = %v", r.method, r.path, got)
		}
		for _, h := range []string{"Authorization", "Cookie", "X-Taskto-Boot", "X-Taskto-Installation"} {
			if r.header.Get(h) != "" {
				t.Errorf("%s %s carries %s", r.method, r.path, h)
			}
		}
		if r.method == http.MethodPost && r.path == "/turns" {
			var spec cliworker.NodeTurnSpec
			if err := cliworker.DecodeStrict(bytes.NewReader(r.body), cliworker.NodeMaxStartBody, &spec); err != nil {
				t.Fatalf("the start does not decode into the contract: %v", err)
			}
			if spec.User != e.owner.id || spec.Identity != identity || spec.ToolsToken != "" || spec.FallbackSession == spec.Session {
				t.Errorf("spec = %+v", spec)
			}
		}
	}
}

func TestEveryRequestToTheComputerIsOfItsOwnUser(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.other.connect(cliworker.Claude)
	mine, theirs := e.conversation(e.owner), e.conversation(e.other)
	e.turn(mine, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "mine"})
	before := len(n.requests())
	d := done(e.turn(theirs, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "theirs"}))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if len(n.requests()) != before {
		t.Fatal("another person's turn reached the owner's computer")
	}
	if len(clitest.Calls(t, n.dirs[cliworker.Claude].Config(cliworker.Claude))) != 1 {
		t.Fatal("the computer ran more than its owner's turn")
	}
}

func TestPickSkipsAComputerThatIsNotTheOwners(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	if _, err := e.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	conv := e.conversation(e.owner)
	p := e.principal(e.owner.id, e.ws, conv)
	if c, refusal, err := e.svc.pick(context.Background(), p, cliworker.Claude); err != nil || refusal != "" || c.row.node != n.id {
		t.Fatalf("pick = %+v, %q, %v", c, refusal, err)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET user_id = ?, identity = (SELECT cli_identity FROM users WHERE id = ?) WHERE id = ?`, e.other.id, e.other.id, n.id); err != nil {
		t.Skip("the schema refuses to move a computer to another user: " + err.Error())
	}
	if c, refusal, _ := e.svc.pick(context.Background(), p, cliworker.Claude); refusal == "" || c.row.id != 0 {
		t.Fatalf("pick chose %+v for a computer that is not the owner's", c)
	}
}

func TestAPinnedTurnNeverReachesAMovedAccount(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	picked := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	other := e.realNode(e.owner.id, clitest.Scenario{})
	conv := e.conversation(e.owner)
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": other.id}), http.StatusOK)
	if _, err := e.svc.start(context.Background(), p, req, fmtID(conv, "t1"), choice{row: picked}, ""); err == nil {
		t.Fatal("a turn started for an account that moved to another computer after the pick")
	}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if _, err := e.svc.start(context.Background(), p, req, fmtID(conv, "t2"), choice{row: picked}, ""); err == nil {
		t.Fatal("a turn started for an account that went back to the server")
	}
	if len(n.requests()) != 0 || len(other.requests()) != 0 || e.rows() != 0 {
		t.Fatal("a request left for a destination that was not selected")
	}
}

func TestAComputerOfAnotherUserIsRefusedByTheRow(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.other.id, clitest.Scenario{})
	mine := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	conv := e.conversation(e.owner)
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	forged := mine
	forged.node = n.id
	_, err := e.svc.start(context.Background(), p, req, fmtID(conv, "t1"), choice{row: forged}, "")
	if err == nil || len(n.requests()) != 0 || e.rows() != 0 {
		t.Fatalf("err = %v, requests = %d, rows = %d", err, len(n.requests()), e.rows())
	}
}

func TestAForgedPageEndsTheTurn(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			return false
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"events":[{"seq":5,"type":"text","text":"x"}],"done":false}`))
		return true
	}
	n.mu.Unlock()
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "does not accept") {
		t.Fatalf("done = %+v", d)
	}
	if ended, kind, _, _ := e.rowState(fmtID(conv, "t1")); !ended || kind != "revoked" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
	if n.count(http.MethodPost, "/turns/"+fmtID(conv, "t1")+"/stop") != 1 {
		t.Fatal("the computer was not told to stop")
	}
}

func TestAnUnknownTurnEndsTheRowTerminally(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "no longer has this turn") {
		t.Fatalf("done = %+v", d)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "revoked" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
}

func TestTheNodesDoneEndsTheRowOnce(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{Answer: strings.Repeat("é", 2000)})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	ended, kind, status, text := e.rowState(fmtID(conv, "t1"))
	if !ended || kind != "done" || status != "ok" || len(text) > 2048 || text == "" {
		t.Fatalf("row = %v %q %q %d bytes", ended, kind, status, len(text))
	}
	if again, err := e.svc.endNodeTurn(context.Background(), fmtID(conv, "t1"), nodeEnd{kind: "expired", status: cliworker.StatusFailed}); err != nil || again {
		t.Fatalf("a finished row ended again: %v, %v", again, err)
	}
	if !strings.HasPrefix(text, "é") {
		t.Fatalf("text = %q", text)
	}
}

func TestReplayOfAnEndedTurnStartsNothing(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	body := turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}
	first := done(e.turn(conv, body))
	before := len(n.requests())
	again := done(e.turn(conv, body))
	if again.Status != first.Status || again.Text != first.Text {
		t.Fatalf("replay = %+v, first = %+v", again, first)
	}
	if len(n.requests()) != before || e.rows() != 1 {
		t.Fatalf("the replay sent %d requests and left %d rows", len(n.requests())-before, e.rows())
	}
}

func TestReplayWithTheComputerOfflineWaitsForIt(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, fmtID(conv, "t1"))
	e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
	e.svc.poll = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	code, events, body := e.postWith(ctx, conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if code == http.StatusServiceUnavailable || strings.Contains(body, string(apierr.CodeCLINodeOffline)) {
		t.Fatalf("replay = %d %s: the sidecar reads any non-2xx as the end of the turn", code, body)
	}
	for _, ev := range events {
		if ev.Type == cliworker.EventDone {
			t.Fatalf("a done was sent while the computer was away: %+v", ev)
		}
	}
	if e.rows() != 1 || len(n.requests()) != 0 || e.endKind(fmtID(conv, "t1")) != "" {
		t.Fatalf("rows = %d requests = %d", e.rows(), len(n.requests()))
	}
}

func TestStopEndsTheRowFirst(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{SleepMS: 60_000})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	result := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
		result <- events
	}()
	deadline := time.Now().Add(20 * time.Second)
	for n.count(http.MethodGet, "/turns/"+id+"/events") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the turn did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _, body := e.post(conv, "/cli/stop", map[string]string{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", code, body)
	}
	if ended, kind, status, _ := e.rowState(id); !ended || kind != "stopped" || status != "stopped" {
		t.Fatalf("row ended=%v kind=%q status=%q", ended, kind, status)
	}
	select {
	case events := <-result:
		if d := done(events); d.Status != cliworker.StatusStopped {
			t.Fatalf("done = %+v", d)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the stream did not end after the stop")
	}
	if n.count(http.MethodPost, "/turns/"+id+"/stop") != 1 {
		t.Fatal("the computer was not told to stop")
	}
	var confirmed sql.NullInt64
	if err := e.db.QueryRow(`SELECT stop_confirmed_at FROM node_turns WHERE execution = ?`, id).Scan(&confirmed); err != nil || !confirmed.Valid {
		t.Fatalf("the stop was not confirmed: %v %v", confirmed, err)
	}
}

func TestAnExpiredTurnEndsAtItsDeadline(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	clock := e.clock()
	clock.advance(cliworker.DefaultTurnTimeout + time.Minute)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "ran out of time") {
		t.Fatalf("done = %+v", d)
	}
	if ended, kind, _, _ := e.rowState(id); !ended || kind != "expired" {
		t.Fatalf("row ended=%v kind=%q", ended, kind)
	}
	if n.count(http.MethodGet, "/turns/"+id+"/events") != 0 || n.count(http.MethodPost, "/turns/"+id+"/stop") != 1 {
		t.Fatal("an expired turn was read, or its computer not told to stop")
	}
}

func TestRevokingTheComputerEndsTheTurnAtOnce(t *testing.T) {
	for name, cut := range map[string]string{
		"the computer is removed":     `UPDATE nodes SET removed_at = 5 WHERE id = ?`,
		"the workspace is left":       `DELETE FROM node_workspaces WHERE node_id = ?`,
		"the account is disconnected": `DELETE FROM cli_accounts WHERE node_id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			n := e.realNode(e.owner.id, clitest.Scenario{})
			r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
			conv := e.conversation(e.owner)
			id := fmtID(conv, "t1")
			e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
			if _, err := e.db.Exec(cut, n.id); err != nil {
				t.Fatal(err)
			}
			d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
			if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "no longer allowed") {
				t.Fatalf("done = %+v", d)
			}
			if n.count(http.MethodGet, "/turns/"+id+"/events") != 0 {
				t.Fatal("a turn that lost its access was read from the computer")
			}
		})
	}
}

func TestSessionAfterARestartIsWrittenForTheRowsPin(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	spec := cliworker.TurnSpec{ID: id, User: e.owner.id, CLI: cliworker.Claude, Conversation: conv}
	if got := e.svc.turnPin(context.Background(), e.owner.id, spec); got != r.pin() {
		t.Fatalf("pin = %+v, want %+v", got, r.pin())
	}
	p := e.principal(e.owner.id, e.ws, conv)
	e.svc.recordEvent(context.Background(), p, r.pin(), id, cliworker.Event{Type: cliworker.EventSession, Session: "11111111-1111-4111-8111-111111111111"})
	if got, _, ok := e.sessionRow(conv, r.id); !ok || got != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("session = %q, %v", got, ok)
	}
}

func TestALateEventOfAMovedPlacementWritesNothing(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	p := e.principal(e.owner.id, e.ws, conv)
	e.svc.recordEvent(context.Background(), p, r.pin(), fmtID(conv, "t1"), cliworker.Event{Type: cliworker.EventSession, Session: "11111111-1111-4111-8111-111111111111"})
	if _, _, ok := e.sessionRow(conv, r.id); ok {
		t.Fatal("a late event of the earlier placement wrote a session")
	}
}

func askingNode(t *testing.T, e *turnEnv) (*realNode, int64) {
	t.Helper()
	n := e.realNode(e.owner.id, clitest.Scenario{Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	return n, e.conversation(e.owner)
}

func questionOf(t *testing.T, e *turnEnv, user, conv int64) cliworker.PermissionRequest {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		qs, err := e.svc.Questions(context.Background(), user, conv)
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) > 0 {
			return qs[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no question came")
	return cliworker.PermissionRequest{}
}

func TestQuestionsMergeTheComputersQuestionsAndAnswersReachIt(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	result := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
		result <- events
	}()
	q := questionOf(t, e, e.owner.id, conv)
	if theirs, err := e.svc.Questions(context.Background(), e.other.id, conv); err != nil || len(theirs) != 0 {
		t.Fatalf("another person sees the question: %v %v", theirs, err)
	}
	if err := e.svc.Answer(context.Background(), e.other.id, conv, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("another person answered: %v", err)
	}
	if n.count(http.MethodPost, "/permissions/answer") != 0 {
		t.Fatal("another person's answer reached the computer")
	}
	if err := e.svc.Answer(context.Background(), e.owner.id, conv, q.ID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case events := <-result:
		if d := done(events); d.Status != cliworker.StatusOK {
			t.Fatalf("done = %+v", d)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the turn did not finish after the answer")
	}
}

type shadowing struct {
	userWorker
	from func() []cliworker.PermissionRequest
}

func (s *shadowing) Permissions(context.Context, int64, int64) ([]cliworker.PermissionRequest, error) {
	return s.from(), nil
}

func TestAShadowingNodeQuestionIsHidden(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	finish := e.askingTurn(n, conv)
	defer finish()
	q := questionOf(t, e, e.owner.id, conv)
	e.svc.worker = &shadowing{userWorker: e.svc.worker, from: func() []cliworker.PermissionRequest {
		mine := q
		mine.Tool = "the server's own"
		return []cliworker.PermissionRequest{mine}
	}}
	qs, err := e.svc.Questions(context.Background(), e.owner.id, conv)
	if err != nil || len(qs) != 1 || qs[0].Tool != "the server's own" {
		t.Fatalf("questions = %+v, %v", qs, err)
	}
	_ = n
}

func TestAnOfflineComputerAddsNoQuestionsAndNoError(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	finish := e.askingTurn(n, conv)
	defer finish()
	questionOf(t, e, e.owner.id, conv)
	e.svc.poll = 10 * time.Millisecond
	e.link().drop(n.id)
	if qs, err := e.svc.Questions(context.Background(), e.owner.id, conv); err != nil || len(qs) != 0 {
		t.Fatalf("questions = %+v, %v", qs, err)
	}
	if _, whole, err := e.svc.QuestionsRead(context.Background(), e.owner.id, conv); err != nil || whole {
		t.Fatalf("an offline computer's turn is read as whole: %v, %v", whole, err)
	}
	e.link().set(n.id, n.remote())
	if qs, whole, err := e.svc.QuestionsRead(context.Background(), e.owner.id, conv); err != nil || !whole || len(qs) != 1 {
		t.Fatalf("back online: %+v, whole %v, %v", qs, whole, err)
	}
}

func TestProvidersListsANodeOnlyCLIOnlyWithADirectory(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	has := func() bool {
		for _, p := range e.svc.Providers() {
			if p.CLI == string(cliworker.Claude) {
				return true
			}
		}
		return false
	}
	if has() {
		t.Fatal("a CLI the server lacks is listed with no node directory")
	}
	e.svc.SetNodes(fakeNodes{})
	if !has() {
		t.Fatal("a CLI that may be on a computer is not listed")
	}
}

func TestRunnableModelsFollowTheComputer(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	n := e.realNode(e.owner.id, clitest.Scenario{})
	conv := e.conversation(e.owner)
	if e.runnable(e.owner, cliworker.Claude) {
		t.Fatal("models are offered with no account")
	}
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	_ = conv
	if !e.runnable(e.owner, cliworker.Claude) {
		t.Fatal("no models are offered for a CLI installed only on the person's computer")
	}
	if e.runnable(e.other, cliworker.Claude) {
		t.Fatal("another person is offered the owner's computer")
	}
	e.addAccount(e.other.id, cliworker.Claude, 1, "connected")
	if e.runnable(e.other, cliworker.Claude) {
		t.Fatal("a server account is offered models for a CLI the server lacks")
	}
	e.svc.SetNodes(nil)
	if e.runnable(e.owner, cliworker.Claude) {
		t.Fatal("models are offered with no node directory")
	}
}
