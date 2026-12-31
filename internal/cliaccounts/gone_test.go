//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/unattended"
)

type goneEnv struct {
	*errandEnv
	setup int64
}

func (x *errandEnv) workerIs(p cliworker.Presence) {
	x.svc.presence = func(context.Context) cliworker.Presence { return p }
}

func newGoneEnv(t *testing.T) *goneEnv {
	t.Helper()
	x := newErrandEnv(t, nil)
	x.workerIs(cliworker.PresenceAway)
	return &goneEnv{errandEnv: x, setup: x.number(`SELECT id FROM workspaces WHERE is_setup = 1`)}
}

func (g *goneEnv) path() string { return fmt.Sprintf("/api/workspaces/%d/cli-worker/turns", g.setup) }

func (g *goneEnv) open(turn string) {
	g.t.Helper()
	g.sql(`INSERT INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, state, launches, created_at)
		VALUES ('errand', ?1, ?1, ?2, ?3, ?4, 'claude', 'default', 'claude.1', 1, 'started', 1, 1)`, turn, g.owner.id, g.ws, g.conv)
}

func (g *goneEnv) declare(c *client, turns int) *httptest.ResponseRecorder {
	g.t.Helper()
	return c.do(http.MethodPost, g.path()+"/gone", map[string]any{"turns": turns, "password": password})
}

func (g *goneEnv) refused(rec *httptest.ResponseRecorder, status int, code apierr.Code) {
	g.t.Helper()
	if rec.Code != status || errorCode(g.t, rec) != string(code) {
		g.t.Fatalf("reply = %d %s, want %d %s", rec.Code, rec.Body, status, code)
	}
	if n := g.number(`SELECT count(*) FROM unattended_turns WHERE state = 'ended' OR gone = 1`); n != 0 {
		g.t.Fatalf("%d turns were settled by a refused request", n)
	}
	if n := g.number(`SELECT count(*) FROM unattended_gone_stops`); n != 0 {
		g.t.Fatalf("a refused request left %d stops", n)
	}
	if got := g.events(g.setup, audit.CLIWorkerTurnsGone); len(got) != 0 {
		g.t.Fatalf("a refused request was audited: %+v", got)
	}
	if _, times := g.endedAs(); times != 0 {
		g.t.Fatal("a refused request told the feature that its turn ended")
	}
}

func TestTheOperatorDeclaresTheTurnsOfARemovedWorkerGone(t *testing.T) {
	g := newGoneEnv(t)
	g.open("t1")
	g.sql(`INSERT INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, state, created_at)
		VALUES ('errand', 'left', 'left', 9999, 8888, 7777, 'claude', 'default', 'claude.1', 1, 'claimed', 1)`)
	rec := g.owner.do(http.MethodGet, g.path(), nil)
	expect(t, rec, http.StatusOK)
	var fields map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"turns": 2.0, "workspaces": 2.0, "on_computers": 0.0, "worker": "away", "unconfirmed": true}
	if fmt.Sprint(fields) != fmt.Sprint(want) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the counts = %v, want %v and nothing else", fields, want)
	}
	rec = g.declare(g.owner, 2)
	expect(t, rec, http.StatusOK)
	if got := decode[WorkerTurnsGone](t, rec); got.Turns != 2 {
		t.Fatalf("reply = %+v", got)
	}
	if n := g.number(`SELECT count(*) FROM unattended_turns WHERE state = 'ended' AND gone = 1 AND launches > 0 AND stop_reason = 'effects_unknown'`); n != 2 {
		t.Fatalf("%d turns are settled as work that may have run", n)
	}
	if n := g.number(`SELECT count(*) FROM errand_ends WHERE ran = 1 AND reason = 'effects_unknown' AND status = ''`); n != 2 {
		t.Fatalf("the feature heard of %d turns that may have run", n)
	}
	events := g.events(g.setup, audit.CLIWorkerTurnsGone)
	if len(events) != 1 || *events[0].ActorID != g.owner.id || fmt.Sprint(events[0].Details) != "map[turns:2 workspaces:2]" {
		t.Fatalf("events = %+v", events)
	}
	if got := decode[WorkerTurns](t, g.owner.do(http.MethodGet, g.path(), nil)); got.Turns != 0 {
		t.Fatalf("after it = %+v", got)
	}
	if rec := g.declare(g.owner, 2); rec.Code != http.StatusConflict || errorCode(t, rec) != string(apierr.CodeCLIWorkerTurnsNone) {
		t.Fatalf("again = %d %s", rec.Code, rec.Body)
	}
}

func TestTurnsAreNotGoneWhileTheirWorkerMayAnswer(t *testing.T) {
	for p, code := range map[cliworker.Presence]apierr.Code{
		cliworker.PresenceAnswers: apierr.CodeCLIWorkerAnswers,
		cliworker.PresenceUnknown: apierr.CodeCLIWorkerUnknown,
	} {
		t.Run(string(p), func(t *testing.T) {
			g := newGoneEnv(t)
			g.open("t1")
			g.workerIs(p)
			g.refused(g.declare(g.owner, 1), http.StatusConflict, code)
		})
	}
	t.Run("nobody said where the worker is", func(t *testing.T) {
		g := newGoneEnv(t)
		g.open("t1")
		g.svc.presence = nil
		g.refused(g.declare(g.owner, 1), http.StatusConflict, apierr.CodeCLIWorkerUnknown)
	})
}

func TestTheTurnOfAPairedComputerIsNeverDeclaredGone(t *testing.T) {
	g := newGoneEnv(t)
	g.open("t1")
	node := g.addNode(g.owner.id, g.ws, "Laptop")
	g.addAccount(g.owner.id, cliworker.Claude, 2, "connected")
	g.sql(`UPDATE cli_accounts SET node_id = ? WHERE user_id = ? AND slot = 2`, node, g.owner.id)
	g.openNodeTurn(g.owner.id, g.ws, g.conv, node, g.rowOf(g.owner.id, cliworker.Claude, 2), "t1")
	if got := decode[WorkerTurns](t, g.owner.do(http.MethodGet, g.path(), nil)); got.Turns != 0 || got.OnComputers != 1 {
		t.Fatalf("counts = %+v", got)
	}
	g.refused(g.declare(g.owner, 1), http.StatusConflict, apierr.CodeCLIWorkerTurnsPaired)
	g.open("t2")
	expect(t, g.declare(g.owner, 1), http.StatusOK)
	if s := g.number(`SELECT count(*) FROM unattended_turns WHERE turn = 't1' AND state = 'started' AND gone = 0`); s != 1 {
		t.Fatal("the paired computer's turn was settled with the worker's")
	}
}

func TestOnlyTheOperatorDeclaresTurnsGone(t *testing.T) {
	g := newGoneEnv(t)
	g.open("t1")
	member := g.invite(g.owner, g.setup, "member@example.com")
	admin := g.invite(g.owner, g.setup, "admin@example.com")
	own := fmt.Sprintf("/api/workspaces/%d/cli-worker/turns", g.secondWorkspace(admin))
	if rec := admin.do(http.MethodGet, own, nil); rec.Code != http.StatusForbidden {
		t.Errorf("an admin of another workspace reads the counts: %d %s", rec.Code, rec.Body)
	}
	g.refused(admin.do(http.MethodPost, own+"/gone", map[string]any{"turns": 1, "password": password}), http.StatusForbidden, apierr.CodeOperatorOnly)
	g.refused(admin.do(http.MethodPost, own+"/gone", map[string]any{"turns": 1, "password": "not the password"}), http.StatusForbidden, apierr.CodeOperatorOnly)
	for name, c := range map[string]*client{"a member": member, "an admin of another workspace": admin, "nobody": {e: g.env}} {
		status := http.StatusForbidden
		if c.cookie == nil {
			status = http.StatusUnauthorized
		}
		if rec := c.do(http.MethodGet, g.path(), nil); rec.Code != status {
			t.Errorf("%s reads the counts: %d %s", name, rec.Code, rec.Body)
		}
		rec := g.declare(c, 1)
		want := apierr.CodeAdminOnly
		if c.cookie == nil {
			want = apierr.CodeNotLoggedIn
		}
		g.refused(rec, status, want)
	}
	made := g.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", g.setup), map[string]any{"name": "script"})
	expect(t, made, http.StatusCreated)
	secret := decode[struct {
		Token string `json:"token"`
	}](t, made).Token
	for method, path := range map[string]string{http.MethodGet: g.path(), http.MethodPost: g.path() + "/gone"} {
		r := httptest.NewRequest(method, path, strings.NewReader(fmt.Sprintf(`{"turns":1,"password":%q}`, password)))
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		g.h.ServeHTTP(rec, r)
		g.refused(rec, http.StatusForbidden, apierr.CodeTokenRefused)
	}
	g.refused(g.owner.do(http.MethodPost, g.path()+"/gone", map[string]any{"turns": 1, "password": "not the password"}), http.StatusForbidden, apierr.CodeWrongPassword)
}

func TestTheOperatorsRoleIsReadAgainInTheTransaction(t *testing.T) {
	g := newGoneEnv(t)
	g.open("t1")
	member := g.invite(g.owner, g.setup, "member@example.com")
	tx, err := g.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if n, err := g.svc.declareGoneTx(context.Background(), tx, member.id, 1); err == nil || n != 0 {
		t.Fatalf("a member's declaration settled %d turns, err %v", n, err)
	}
}

func TestMoreTurnsThanWereShownAreNotDeclaredGone(t *testing.T) {
	g := newGoneEnv(t)
	g.open("t1")
	g.open("t2")
	g.refused(g.declare(g.owner, 1), http.StatusConflict, apierr.CodeCLIWorkerTurnsChanged)
}

func TestAWorkerThatComesBackStopsAGoneTurnAndNobodyShowsIt(t *testing.T) {
	g := newGoneEnv(t)
	g.scenario(clitest.Scenario{SleepMS: 20000})
	first := g.inBackground(context.Background(), g.body("t1", 1))
	eventually(t, "the CLI didn't start", func() bool { return g.runs() == 1 })
	g.relay.unreachable(true)
	expect(t, g.declare(g.owner, 1), http.StatusOK)
	if end, times := g.endedAs(); times != 1 || !end.MayHaveRun || end.Reason != unattended.ReasonUnknown {
		t.Fatalf("the feature heard %+v, %d times", end, times)
	}
	if err := g.svc.StopGone(context.Background()); err != nil {
		t.Fatal(err)
	}
	if g.number(`SELECT count(*) FROM unattended_gone_stops`) != 1 {
		t.Fatal("the stop was given up while the worker was away")
	}
	g.relay.unreachable(false)
	g.workerIs(cliworker.PresenceAnswers)
	turn, ok := g.worker.Turn(g.id("t1"))
	if !ok || turn.Over() {
		t.Fatal("the test's worker lost its turn")
	}
	if d := done(g.turn(g.conv, g.body("t1", 1))); d.Status == cliworker.StatusOK || turn.Over() {
		t.Fatalf("a gone turn was followed to its end: %+v", d)
	}
	eventually(t, "the process went on", func() bool {
		_ = g.svc.StopGone(context.Background())
		return turn.Over() && g.number(`SELECT count(*) FROM unattended_gone_stops`) == 0
	})
	g.ends(first)
	if d := done(g.turn(g.conv, g.body("t1", 1))); d.Status == cliworker.StatusOK || g.runs() != 1 {
		t.Fatalf("the work ran again: %+v, %d runs", d, g.runs())
	}
	if _, times := g.endedAs(); times != 1 {
		t.Fatalf("the feature was told %d times", times)
	}
}

func TestAStuckGoneTurnDoesntKeepTheOthersRunning(t *testing.T) {
	g := newGoneEnv(t)
	g.open("stuck")
	g.open("t2")
	expect(t, g.declare(g.owner, 2), http.StatusOK)
	g.workerIs(cliworker.PresenceAnswers)
	eventually(t, "the second turn was never stopped", func() bool {
		_ = g.svc.StopGone(context.Background())
		return g.stopped("t2")
	})
	var left []string
	owed, err := unattended.GoneStops(context.Background(), g.db, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range owed {
		left = append(left, o.Turn)
	}
	if !slices.Equal(left, []string{"stuck"}) {
		t.Fatalf("still owed = %v", left)
	}
}

func TestWhoCanConfirmTheEndOfATurn(t *testing.T) {
	for _, c := range []struct {
		mode     Mode
		presence cliworker.Presence
		away     bool
	}{
		{Container, cliworker.PresenceAnswers, false},
		{Container, cliworker.PresenceUnknown, false},
		{Container, cliworker.PresenceAway, true},
		{Off, cliworker.PresenceAnswers, true},
		{Off, cliworker.PresenceAway, true},
	} {
		e := newEnv(t, c.mode, nil)
		e.svc.presence = func(context.Context) cliworker.Presence { return c.presence }
		if got := e.svc.WorkerAway(context.Background()); got != c.away {
			t.Errorf("mode %s, worker %s: nobody can confirm = %v", c.mode, c.presence, got)
		}
	}
}
