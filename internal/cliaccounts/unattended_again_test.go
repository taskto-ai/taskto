//go:build unix

package cliaccounts

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/unattended"
)

func TestAClaimedTurnSentAgainWithOtherWorkOrWordsNeverStarts(t *testing.T) {
	for name, change := range map[string]func(b *turnBody){
		"the work of another item": func(b *turnBody) { b.Inputs, b.Prompt = []int64{2}, "the other errand" },
		"the same words for it":    func(b *turnBody) { b.Inputs = []int64{2} },
		"other words":              func(b *turnBody) { b.Prompt = "something else" },
		"no work at all":           func(b *turnBody) { b.Inputs = nil },
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.errand(2)
			x.sql(`UPDATE errands SET allowed = 0 WHERE id = 2`)
			x.claimed("t1")
			body := x.body("t1", 1)
			change(&body)
			if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusFailed || d.Text != unattendedChanged {
				t.Fatalf("done = %+v", d)
			}
			if n := x.runs(); n != 0 {
				t.Fatalf("the CLI ran %d times", n)
			}
			x.runsOK("t1", 1)
		})
	}
}

func TestTheHistoryIsPartOfWhatWasClaimed(t *testing.T) {
	said := []historyEntry{{Role: "user", Text: "the first plan"}, {Role: "assistant", Text: "noted"}}
	for name, history := range map[string][]historyEntry{
		"changed":        {{Role: "user", Text: "another plan"}, {Role: "assistant", Text: "noted"}},
		"said by others": {{Role: "assistant", Text: "the first plan"}, {Role: "assistant", Text: "noted"}},
		"left out":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			x.claimedWith("t1", said)
			body := x.body("t1", 1)
			body.History = history
			if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusFailed || d.Text != unattendedChanged || x.runs() != 0 {
				t.Fatalf("done = %+v after %d runs", d, x.runs())
			}
			body.History, body.Replay = said, true
			if d := done(x.turn(x.conv, body)); d.Status != cliworker.StatusOK || x.runs() != 1 {
				t.Fatalf("the same submission again = %+v after %d runs", d, x.runs())
			}
		})
	}
}

func TestAnEmptyHistoryIsTheSameAsNone(t *testing.T) {
	if submissionOf(turnRequest{Prompt: "run it"}) != submissionOf(turnRequest{Prompt: "run it", History: []historyEntry{}}) {
		t.Fatal("a retry that says it has no history counts as another submission")
	}
}

func (x *errandEnv) sessionOf(turn string) string {
	x.t.Helper()
	at := x.svc.turnPin(context.Background(), x.owner.id, cliworker.TurnSpec{ID: x.id(turn), CLI: cliworker.Claude})
	s, found, err := x.svc.session(context.Background(), x.conv, at)
	if err != nil || !found {
		x.t.Fatalf("no session: %v", err)
	}
	return s
}

func (x *errandEnv) asks(session, command string) chan bool {
	x.t.Helper()
	conn, err := net.Dial("unix", filepath.Join(x.layout.Root, ".approve.sock"))
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { _ = conn.Close() })
	hook := map[string]any{"hook_event_name": "PreToolUse", "session_id": session, "tool_name": "Bash", "tool_input": map[string]any{"command": command}}
	b, err := json.Marshal(map[string]any{"cli": "claude", "hook": hook})
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		x.t.Fatal(err)
	}
	answered := make(chan bool, 1)
	go func() {
		var reply struct {
			Allow bool `json:"allow"`
		}
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err == nil && json.Unmarshal(line, &reply) == nil {
			answered <- reply.Allow
		}
	}()
	return answered
}

func (x *errandEnv) questions(want int) []cliworker.PermissionRequest {
	x.t.Helper()
	var asked []cliworker.PermissionRequest
	eventually(x.t, "the questions never came", func() bool {
		asked, _ = x.svc.Questions(context.Background(), x.owner.id, x.conv)
		return len(asked) == want
	})
	return asked
}

func TestOneAuthorizationAtATime(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp")
	x := newErrandEnv(t, nil)
	x.runningErrand()
	session := x.sessionOf("t1")
	answers := []chan bool{x.asks(session, "touch one"), x.asks(session, "touch two")}
	asked := x.questions(2)
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	put(x.relay, &x.relay.eachAllow, func() {
		arrived <- struct{}{}
		<-release
	})
	results := make(chan error, 2)
	for _, q := range asked {
		go func() { results <- x.allow(q.ID) }()
	}
	<-arrived
	select {
	case <-arrived:
		t.Error("two authorizations were on their way at once")
	case <-time.After(300 * time.Millisecond):
	}
	if err := x.withdraw(); err != nil {
		t.Fatal(err)
	}
	close(release)
	given := 0
	for range asked {
		if err := <-results; err == nil {
			given++
		}
	}
	if given > 1 {
		t.Fatalf("%d questions were allowed after the work was withdrawn", given)
	}
	allowed := 0
	for _, a := range answers {
		select {
		case ok := <-a:
			if ok {
				allowed++
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a question was never answered")
		}
	}
	if allowed > 1 {
		t.Fatalf("the worker let %d questions through", allowed)
	}
}

func TestAnAuthorizationWhoseReplyIsLostIsTheTurnsLast(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runningErrand()
	reached, err := x.svc.worker.reach(t.Context(), x.owner.id)
	if err != nil {
		t.Fatal(err)
	}
	send := func(reply error) error {
		return x.svc.authorize(t.Context(), x.id("t1"), reached, func(context.Context, cliworker.Mark) error { return reply })
	}
	if err := send(nil); err != nil {
		t.Fatal(err)
	}
	if err := send(cliworker.ErrBadReply); !errors.Is(err, cliworker.ErrBadReply) {
		t.Fatalf("authorize = %v", err)
	}
	if err := send(nil); !errors.Is(err, errTurnStopped) {
		t.Fatalf("another authorization while one may still be on its way = %v", err)
	}
}

func TestAnAuthorizationThatTookLongToArriveIsRefused(t *testing.T) {
	t.Run("an Allow", func(t *testing.T) {
		x := newErrandEnv(t, nil)
		x.scenario(clitest.Scenario{Tool: touchFile})
		ended := x.inBackground(t.Context(), x.body("t1", 1))
		q := x.question()
		put(x.relay, &x.relay.onAllow, func() { time.Sleep(authorizeFor + 100*time.Millisecond) })
		if err := x.allow(q.ID); err == nil {
			t.Fatal("an Allow that came too late was followed")
		}
		x.worker.Stop(x.id("t1"))
		if d := x.ends(ended); d.Status != cliworker.StatusStopped {
			t.Fatalf("done = %+v", d)
		}
	})
	t.Run("a start", func(t *testing.T) {
		x := newErrandEnv(t, nil)
		put(x.relay, &x.relay.onBegin, func() { time.Sleep(authorizeFor + 100*time.Millisecond) })
		if d := done(x.turn(x.conv, x.body("t1", 1))); d.Status == cliworker.StatusOK || x.runs() != 0 {
			t.Fatalf("a start that came too late ran: %+v", d)
		}
	})
}

func TestAWorkerThatKeepsTheWebOnIsNeverSentTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	put(x.relay, &x.relay.keepsWeb, true)
	x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), unattended.ReasonOutdated)
	if n := get(x.relay, &x.relay.starts); n != 0 {
		t.Fatalf("the worker was sent %d turns", n)
	}
	if d := done(x.turn(x.conv, x.ordinary("t2"))); d.Status != cliworker.StatusOK {
		t.Fatalf("an ordinary turn on that worker = %+v", d)
	}
}

func TestOnlyATurnWithoutItsOwnerLosesItsWebTools(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runsOK("t1", 1)
	if d := done(x.turn(x.conv, x.ordinary("t2"))); d.Status != cliworker.StatusOK {
		t.Fatalf("the ordinary turn = %+v", d)
	}
	calls := turnCalls(t, x.dirs(x.owner.id).Config(cliworker.Claude))
	if len(calls) != 2 {
		t.Fatalf("%d turns ran", len(calls))
	}
	for i, off := range []bool{true, false} {
		if slices.Contains(calls[i].Args, "WebFetch,WebSearch") != off {
			t.Errorf("turn %d: web tools off must be %v: %q", i+1, off, calls[i].Args)
		}
	}
}

func TestAWorkerTooOldToGiveAMarkIsNeverSentTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	slots := x.slots(0)
	put(x.relay, &x.relay.noMark, true)
	x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), unattended.ReasonOutdated)
	if get(x.relay, &x.relay.starts) != 0 || slots.Held() != 0 {
		t.Fatalf("the worker was sent %d turns, %d slots held", get(x.relay, &x.relay.starts), slots.Held())
	}
	if n := x.number(`SELECT max(launches) FROM unattended_turns`); n != 0 {
		t.Fatal("the turn counts as launched")
	}
}

func TestAQuestionOfTwoTurnsIsRefused(t *testing.T) {
	for name, first := range map[string]string{"unattended": "t1", "owner": "mine"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", "/tmp")
			x := newErrandEnv(t, nil)
			x.sql(`UPDATE errands SET tools = 1`)
			own := func(turn string) turnBody {
				b := x.body(turn, 1)
				b.Inputs = nil
				return b
			}
			if d := done(x.turn(x.conv, own("before"))); d.Status != cliworker.StatusOK {
				t.Fatalf("before = %+v", d)
			}
			for _, body := range []turnBody{x.body("t1", 1), own("mine")} {
				x.scenario(clitest.Scenario{SleepMS: 60_000})
				runs := x.runs()
				x.inBackground(t.Context(), body)
				eventually(t, "the CLI never started", func() bool { return x.runs() > runs })
			}
			session := x.sessionOf("mine")
			answer := x.asks(session, "touch proof.txt")
			select {
			case allowed := <-answer:
				if allowed {
					t.Fatal("a question of two turns was allowed")
				}
			case <-time.After(3 * time.Second):
				t.Error("a question of two turns waits to be given to one of them")
			}
			x.worker.Stop(x.id(first))
			eventually(t, "the turn went on", func() bool { turn, ok := x.worker.Turn(x.id(first)); return !ok || turn.Over() })
			time.Sleep(200 * time.Millisecond)
			x.questions(0)
			x.asks(session, "touch later.txt")
			if q := x.questions(1)[0]; q.Turn == x.id(first) {
				t.Fatalf("a later question is listed under %s", q.Turn)
			}
		})
	}
}

func (x *errandEnv) space(name string) int64 {
	x.t.Helper()
	res, err := x.db.Exec(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?)`, x.ws, name)
	if err != nil {
		x.t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		x.t.Fatal(err)
	}
	return id
}

func (x *errandEnv) copied(space int64) {
	x.sql(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit) SELECT ?, id, generation, name, '' FROM spaces WHERE id = ?`, x.conv, space)
}

func (x *errandEnv) withFiles(onPrepare func()) (space int64) {
	x.t.Helper()
	x.svc.SetUnattended(filesKind{files: true})
	space = x.space("Sales")
	x.sql(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, x.owner.id)
	files := newFakeFiles()
	files.prepare = clifiles.Prepared{Available: true}
	files.onPrep = func() {
		x.copied(space)
		if onPrepare != nil {
			onPrepare()
		}
	}
	x.svc.SetFiles(files)
	return space
}

func TestATurnWithFilesRunsWhileItsSpacesAreOpen(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.withFiles(nil)
	x.runsOK("t1", 1)
}

func TestLosingACopiedSpaceBeforeTheLaunchStopsTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	space := x.withFiles(nil)
	put(x.relay, &x.relay.onStart, func() { x.sql(`DELETE FROM space_members WHERE space_id = ?`, space) })
	x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), unattended.ReasonSpaceLost)
}

func TestTheLastCheckBeforeTheLaunchReadsTheCopiesThemselves(t *testing.T) {
	for name, c := range map[string]struct {
		change func(x *errandEnv, space int64)
		reason string
	}{
		"a space the owner can't open": {func(x *errandEnv, _ int64) { x.copied(x.space("Board")) }, unattended.ReasonSpaceLost},
		"a space that had this id before": {func(x *errandEnv, space int64) {
			x.sql(`UPDATE cli_file_copies SET generation = generation + 100 WHERE space_id = ?`, space)
		}, unattended.ReasonSpaceLost},
		"a space the policy denies": {func(x *errandEnv, space int64) {
			var generation int64
			if err := x.db.QueryRow(`SELECT generation FROM spaces WHERE id = ?`, space).Scan(&generation); err != nil {
				x.t.Fatal(err)
			}
			x.policy(x.ws, func(u *agentpolicy.Update) {
				u.DeniedSpaces = &[]agentpolicy.SpaceRef{{ID: space, Generation: generation}}
			})
		}, unattended.ReasonSpaceLost},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			var space int64
			space = x.withFiles(func() { c.change(x, space) })
			x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), c.reason)
		})
	}
}

func (x *errandEnv) denies(spaces ...int64) {
	x.t.Helper()
	p := agentpolicy.New(x.db)
	p.OnSaved(x.svc.PolicySaved)
	current, err := p.Get(context.Background(), x.ws)
	if err != nil {
		x.t.Fatal(err)
	}
	refs := []agentpolicy.SpaceRef{}
	for _, space := range spaces {
		refs = append(refs, agentpolicy.SpaceRef{ID: space, Generation: x.number(`SELECT generation FROM spaces WHERE id = ?`, space)})
	}
	none := []string{}
	off := false
	if _, _, err := p.Save(context.Background(), x.ws, x.owner.id, agentpolicy.Update{Version: &current.Version, DeniedClasses: &none, ApprovalClasses: &none, AllowedModels: &none,
		DenyPersonalProviders: &off, DenyPersonalCLILogins: &off, AllowAll: &current.AllowAll, DeniedSpaces: &refs}); err != nil {
		x.t.Fatal(err)
	}
}

func (x *errandEnv) stopIs(want string) {
	x.t.Helper()
	if _, reason := x.state("t1"); reason != want {
		x.t.Fatalf("the stop is %q, want %q", reason, want)
	}
}

func (x *errandEnv) joinedSpace(name string, user int64) int64 {
	x.t.Helper()
	space := x.space(name)
	x.sql(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, user)
	return space
}

func TestAPolicyThatDeniesACopiedSpaceStopsTheRunningTurnInItsTransaction(t *testing.T) {
	x := newErrandEnv(t, nil)
	space := x.withFiles(nil)
	x.runningErrand()
	x.denies(space)
	x.stopIs(unattended.ReasonSpaceLost)
}

func TestAPolicyThatDeniesASpaceTheTurnDidntCopyStopsItToo(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.withFiles(nil)
	other := x.joinedSpace("Other", x.owner.id)
	x.runningErrand()
	x.denies(other)
	x.stopIs(unattended.ReasonSpaceLost)
}

func TestASpaceDeniedAndGivenBackBeforeTheFirstLaunchStopsTheTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	space := x.withFiles(nil)
	x.claimed("t1")
	x.denies(space)
	x.denies()
	x.stopIs(unattended.ReasonSpaceLost)
}

func TestAPolicyStopsOnlyTheTurnsThatLoseASpace(t *testing.T) {
	for name, c := range map[string]struct {
		files  bool
		denied func(x *errandEnv, space int64)
	}{
		"a turn without files": {false, func(x *errandEnv, space int64) { x.denies(space) }},
		"a space that only others have": {true, func(x *errandEnv, _ int64) {
			x.denies(x.joinedSpace("Theirs", x.invite(x.owner, x.ws, "third@example.com").id))
		}},
		"a space that was already denied":  {true, nil},
		"a policy that gives a space back": {true, func(x *errandEnv, _ int64) { x.denies() }},
	} {
		t.Run(name, func(t *testing.T) {
			x := newErrandEnv(t, nil)
			space := x.withFiles(nil)
			x.svc.SetUnattended(filesKind{files: c.files})
			before := x.joinedSpace("Before", x.owner.id)
			x.denies(before)
			x.claimed("t1")
			if c.denied != nil {
				c.denied(x, space)
			} else {
				x.denies(before, x.space("Nobody's"))
			}
			x.stopIs("")
		})
	}
}

func TestEveryLossOfASpaceOwesTheStopOfTurnsWithFiles(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		stops  bool
	}{
		"removed from the space":   {`DELETE FROM space_members WHERE space_id = ?`, true},
		"made a viewer":            {`UPDATE space_members SET role = 'viewer' WHERE space_id = ?`, true},
		"space archived":           {`UPDATE spaces SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, true},
		"space removed":            {`DELETE FROM spaces WHERE id = ?`, true},
		"deletion of it requested": {`INSERT INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_at, purge_after) SELECT workspace_id, id, generation, 0, '2026-01-01T00:00:00.000Z', '2026-02-01T00:00:00.000Z' FROM spaces WHERE id = ?`, true},
		"space renamed":            {`UPDATE spaces SET name = 'Other' WHERE id = ?`, false},
	} {
		for _, files := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "", false: ", a turn without files"}[files], func(t *testing.T) {
				x := newErrandEnv(t, nil)
				space := x.withFiles(nil)
				x.svc.SetUnattended(filesKind{files: files})
				x.claimed("t1")
				x.sql(c.change, space)
				want := ""
				if c.stops && files {
					want = unattended.ReasonSpaceLost
				}
				if _, reason := x.state("t1"); reason != want {
					t.Fatalf("the stop is %q, want %q", reason, want)
				}
			})
		}
	}
}

func TestSomeoneElsesLossOfASpaceStopsNobodysTurn(t *testing.T) {
	x := newErrandEnv(t, nil)
	space := x.withFiles(nil)
	third := x.invite(x.owner, x.ws, "third@example.com")
	x.sql(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, third.id)
	x.claimed("t1")
	x.sql(`UPDATE space_members SET role = 'viewer' WHERE user_id = ?`, third.id)
	x.sql(`DELETE FROM space_members WHERE user_id = ?`, third.id)
	if _, reason := x.state("t1"); reason != "" {
		t.Fatalf("the stop is %q", reason)
	}
}

func TestAStopBeforeTheClaimOutlivesARestart(t *testing.T) {
	x := newErrandEnv(t, nil)
	if status, _, _ := x.post(x.conv, "/cli/stop", map[string]string{"turn": "t1"}); status != http.StatusNoContent {
		t.Fatalf("the stop = %d", status)
	}
	x.forgetStops()
	x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), unattended.ReasonStopped)
	if n := x.number(`SELECT count(*) FROM unattended_early_stops`); n != 0 {
		t.Fatalf("%d early stops are left after the claim took it", n)
	}
	x.post(x.conv, "/cli/stop", map[string]string{"turn": "t2"})
	x.sql(`DELETE FROM conversations WHERE id = ?`, x.conv)
	if n := x.number(`SELECT count(*) FROM unattended_early_stops`); n != 0 {
		t.Fatal("an early stop outlived its conversation")
	}
}

func (x *errandEnv) stops(turn string) {
	x.t.Helper()
	if status, _, _ := x.post(x.conv, "/cli/stop", map[string]string{"turn": turn}); status != http.StatusNoContent {
		x.t.Fatalf("the stop = %d", status)
	}
}

func TestAStopOfAnOrdinaryTurnLeavesNothingBehind(t *testing.T) {
	early := `SELECT count(*) FROM unattended_early_stops`
	t.Run("while it runs", func(t *testing.T) {
		x := newErrandEnv(t, nil)
		x.sql(`CREATE TABLE saved (turn TEXT)`)
		x.sql(`CREATE TRIGGER saves AFTER INSERT ON unattended_early_stops BEGIN INSERT INTO saved VALUES (NEW.turn); END`)
		_, ended := x.runningOrdinary()
		x.stops("t1")
		if d := x.ends(ended); d.Status != cliworker.StatusStopped {
			t.Fatalf("done = %+v", d)
		}
		if n := x.number(`SELECT count(*) FROM saved`); n != 0 {
			t.Fatalf("%d early stops were saved for a turn known as an ordinary one", n)
		}
	})
	t.Run("known only to the worker", func(t *testing.T) {
		x := newErrandEnv(t, nil)
		cut, ended := x.runningOrdinary()
		cut()
		x.ends(ended)
		eventually(t, "the request never ended", func() bool {
			x.svc.mu.Lock()
			defer x.svc.mu.Unlock()
			return len(x.svc.ordinary) == 0
		})
		x.restartServer()
		x.stops("t1")
		if n := x.number(early); n != 0 {
			t.Fatalf("%d early stops are left", n)
		}
	})
}

func TestAnEarlyStopIsKeptAsLongAsItsConversation(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.stops("t1")
	x.forgetStops()
	x.sql(`UPDATE unattended_early_stops SET stopped_at = 1`)
	if err := unattended.Sweep(t.Context(), x.db); err != nil {
		t.Fatal(err)
	}
	x.neverRan("t1", 0, done(x.turn(x.conv, x.body("t1", 1))), unattended.ReasonStopped)
}

func TestAComputersStartWhoseReplyWasCutHoldsItsSlotUntilConfirmed(t *testing.T) {
	x := &errandEnv{turnEnv: newTurnEnv(t)}
	x.svc.holdEvery = 20 * time.Millisecond
	slots := x.slots(0)
	n := x.realNode(x.owner.id, clitest.Scenario{SleepMS: 600000})
	x.accountOnNode(n, "claude", cliworker.Claude, 1)
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/stop"):
			panic(http.ErrAbortHandler)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/turns"):
			n.handler.ServeHTTP(httptest.NewRecorder(), r)
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"atta`))
			return true
		}
		return false
	}
	n.mu.Unlock()
	conv := x.conversation(x.owner)
	id := fmtID(conv, "t1")
	if _, events, _ := x.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}); done(events).Status != cliworker.StatusFailed || done(events).Text != errNodeRefused.Error() {
		t.Fatalf("done = %+v", done(events))
	}
	if len(n.w.Activity(n.user)) == 0 {
		t.Fatal("the computer doesn't run the turn")
	}
	x.staysAtOne(slots, "while the computer may run it")
	x.sql(`UPDATE node_turns SET stop_confirmed_at = 9 WHERE execution = ?`, id)
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
}

func TestTheHoldsAreRebuiltOnlyOnceEveryKnownTurnIsHeld(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.slots(0)
	cut, ended := x.runningOrdinary()
	cut()
	x.ends(ended)
	x.restartServer()
	slots := x.slots(0)
	unlock, err := x.svc.lockTurn(t.Context(), x.id("t1"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := x.svc.RebuildHolds(t.Context()); err == nil || slots.Held() != 1 || x.svc.holdsTurn(x.id("t1")) {
			t.Fatalf("a turn that a request holds: %v, %d slots", err, slots.Held())
		}
	}
	unlock()
	if err := x.svc.RebuildHolds(t.Context()); err != nil || slots.Held() != 1 {
		t.Fatalf("rebuilt: %v, %d slots", err, slots.Held())
	}
}

type failingGate struct {
	budgets.Gate
	fails int
}

func (g *failingGate) Reserve(ctx context.Context, t budgets.Turn) (*budgets.Reservation, error) {
	if g.fails > 0 && t.ID != "" {
		g.fails--
		return nil, errors.New("the disk is full")
	}
	return g.Gate.Reserve(ctx, t)
}

func TestAReservationThatCouldntBeTakenOverCountsAndIsTriedAgain(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.slots(0)
	cut, ended := x.runningOrdinary()
	cut()
	x.ends(ended)
	x.restartServer()
	slots := x.slots(0)
	x.svc.SetBudgets(&failingGate{Gate: x.svc.budget, fails: 1})
	if err := x.svc.RebuildHolds(t.Context()); err == nil || x.svc.holdsTurn(x.id("t1")) || slots.Held() != 1 {
		t.Fatalf("without its reservation: %v, %d slots", err, slots.Held())
	}
	if !x.svc.recount.Load() {
		t.Fatal("nothing asks for another count")
	}
	if err := x.svc.RebuildHolds(t.Context()); err != nil || slots.Held() != 1 || !x.svc.holdsTurn(x.id("t1")) {
		t.Fatalf("rebuilt: %v, %d slots", err, slots.Held())
	}
}

func TestTheTurnsTheDatabaseKnowsAreHeldWithoutTheWorker(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.runningErrand()
	x.restartServer()
	slots := x.slots(0)
	x.relay.unreachable(true)
	if err := x.svc.RebuildHolds(t.Context()); err == nil {
		t.Fatal("the count is complete without the worker")
	}
	if n := slots.Held(); n != 1 {
		t.Fatalf("%d slots held", n)
	}
	select {
	case <-x.svc.Counted():
	default:
		t.Fatal("a worker that can't answer keeps new turns waiting")
	}
}

func TestAComputersTurnThatEndedWhileTheServerWasAwayGivesItsSlotBack(t *testing.T) {
	x := &errandEnv{turnEnv: newTurnEnv(t)}
	x.svc.holdEvery = 20 * time.Millisecond
	slots := x.slots(0)
	n := x.realNode(x.owner.id, clitest.Scenario{})
	r := x.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := x.conversation(x.owner)
	id := fmtID(conv, "t1")
	x.openAt(x.owner.id, conv, n.id, r, id, "boot1", 30*time.Minute)
	if _, err := n.remote().StartNodeTurn(t.Context(), cliworker.NodeTurnSpec{ID: id, User: n.user, Identity: n.acct.Identity, CLI: cliworker.Claude, Model: "default", Conversation: conv,
		Session: newUUID(), Prompt: "hello", Permissions: cliworker.Ask, TTLMillis: time.Hour.Milliseconds()}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the turn went on", func() bool { return len(n.w.Activity(n.user)) == 0 })
	if err := x.svc.RebuildHolds(t.Context()); err != nil || slots.Held() != 1 {
		t.Fatalf("rebuilt: %v, %d slots", err, slots.Held())
	}
	eventually(t, "the slot was never given back", func() bool { return slots.Held() == 0 })
	if over, kind, _, _ := x.rowState(id); !over || kind != "done" {
		t.Fatalf("the turn ended here: %v, %q", over, kind)
	}
}

func TestWorkOpenInARestoredDatabaseEndsAsWorkThatMayHaveRun(t *testing.T) {
	x := newErrandEnv(t, nil)
	x.claimed("t1")
	tx, err := x.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := unattended.Restored(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if d := done(x.turn(x.conv, x.body("t1", 1))); !d.EffectsUnknown || x.runs() != 0 {
		t.Fatalf("done = %+v, %d runs", d, x.runs())
	}
	x.recordedEnd("t1")
	if end, times := x.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != unattended.ReasonUnknown {
		t.Fatalf("told %d times: %+v", times, end)
	}
}

func TestARunGoesOnOnlyWhileTheSpacesOfItsFilesAreOpen(t *testing.T) {
	x := newErrandEnv(t, nil)
	open := func() error {
		tx, err := x.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		return x.svc.RoutineSpaces(t.Context(), tx, x.ws, x.owner.id, x.conv)
	}
	space := x.space("Sales")
	x.sql(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, x.owner.id)
	x.copied(space)
	if err := open(); err != nil {
		t.Fatalf("an open space = %v", err)
	}
	x.sql(`DELETE FROM space_members WHERE space_id = ?`, space)
	if refused, ok := unattended.AsRefusal(open()); !ok || refused.Reason != unattended.ReasonSpaceLost {
		t.Fatalf("a lost space = %+v", refused)
	}
}
