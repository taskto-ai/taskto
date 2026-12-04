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
	"taskto.ai/taskto/internal/providers"
)

type cancelOnFind struct {
	*counted
	cancel func()
}

func (c cancelOnFind) FindTurn(user int64, id string) (Turn, bool, error) {
	t, ok, err := c.counted.FindTurn(user, id)
	if ok {
		c.cancel()
	}
	return t, ok, err
}

func TestAServerStopSurvivesAClientDisconnectDuringTheLookup(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{SleepMS: 30_000})
	conv := e.conversation(e.owner)
	result := make(chan []cliworker.Event, 1)
	go func() {
		_, events, _ := e.post(conv, "/cli/turn", turnBody{Turn: "long", CLI: "codex", Model: "default", Prompt: "slow"})
		result <- events
	}()
	eventually(t, "the turn didn't start", func() bool {
		_, ok := e.worker.Turn(fmtID(conv, "long"))
		return ok
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := e.counting()
	e.svc.worker = cancelOnFind{counted: server, cancel: cancel}
	e.postWith(ctx, conv, "/cli/stop", map[string]string{"turn": "long"})
	if server.stops.Load() != 1 {
		t.Fatalf("the server's worker was asked to stop %d times: a stop that the client left behind must still reach the turn", server.stops.Load())
	}
	select {
	case events := <-result:
		if d := done(events); d.Status != cliworker.StatusStopped {
			t.Fatalf("done = %+v", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stopped turn didn't end")
	}
}

func TestAStoppedTurnsQuestionIsNeitherListedNorAnswered(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	r := e.rowOf(e.owner.id, cliworker.Claude, 1)
	finish := e.askingTurn(n, conv)
	defer finish()
	q := questionOf(t, e, e.owner.id, conv)
	if q.Turn != fmtID(conv, "t1") {
		t.Fatalf("the question belongs to %q", q.Turn)
	}
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && len(r.URL.Path) > 5 && r.URL.Path[len(r.URL.Path)-5:] == "/stop" {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	}
	n.mu.Unlock()
	if code, _, _ := e.post(conv, "/cli/stop", map[string]string{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	if ended, kind, _, _ := e.rowState(fmtID(conv, "t1")); !ended || kind != "stopped" {
		t.Fatalf("the first row ended=%v kind=%q", ended, kind)
	}
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, fmtID(conv, "t2"))
	qs, err := e.svc.Questions(context.Background(), e.owner.id, conv)
	if err != nil || len(qs) != 0 {
		t.Fatalf("a stopped turn's question is listed: %+v, %v", qs, err)
	}
	if err := e.svc.Answer(context.Background(), e.owner.id, conv, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("a stopped turn's question was answered: %v", err)
	}
	if n.count(http.MethodPost, "/permissions/answer") != 0 {
		t.Fatal("the answer reached the computer")
	}
}

func TestAnExpiredTurnWhoseEndCannotBeWrittenReturnsTheError(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	r := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, id)
	turn := e.svc.placed().mustTurn(t, e.owner.id, id)
	e.clock().advance(cliworker.DefaultTurnTimeout + time.Minute)
	if _, err := e.db.Exec(`CREATE TRIGGER node_turns_full BEFORE UPDATE ON node_turns BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := time.Now()
	_, done, err := turn.Wait(ctx, 0)
	if err == nil || done || ctx.Err() != nil {
		t.Fatalf("Wait spun on a write that cannot succeed: done=%v err=%v after %v", done, err, time.Since(started))
	}
}

type countingLink struct {
	fakeNodes
	remotes atomic.Int32
}

func (c *countingLink) Remote(int64, int64) (*cliworker.Remote, error) {
	c.remotes.Add(1)
	return nil, ErrNodeOffline
}

func TestAnOfflineComputerIsNotAskedForItsHealth(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	link := &countingLink{fakeNodes: fakeNodes{n.id: false}}
	e.svc.SetNodes(link)
	if !e.svc.computerHas(context.Background(), e.owner.id, n.id, cliworker.Claude) {
		t.Fatal("an offline computer was reported as lacking the CLI: the turn would not fail plainly")
	}
	if link.remotes.Load() != 0 {
		t.Fatalf("an offline computer was asked for its health %d times", link.remotes.Load())
	}
}

func TestAnUnavailableServerCLIWithNoDirectoryReadsNoAccountState(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	e.owner.connect(cliworker.Codex)
	conv := e.conversation(e.owner)
	p := e.principal(e.owner.id, e.ws, conv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	models, err := e.svc.RunnableModels(ctx, p, cliworker.Claude, []providers.ModelChoice{{ID: "default"}})
	if err != nil || len(models) != 0 {
		t.Fatalf("models = %+v, err = %v: main answers nothing and no error for a CLI this server lacks", models, err)
	}
}

func TestAnAnswerNeedsTheComputersQuestionListToBeRead(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	r := e.rowOf(e.owner.id, cliworker.Claude, 1)
	finish := e.askingTurn(n, conv)
	defer finish()
	q := questionOf(t, e, e.owner.id, conv)
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop") || r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/permissions") {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	}
	n.mu.Unlock()
	if code, _, _ := e.post(conv, "/cli/stop", map[string]string{"turn": "t1"}); code != http.StatusNoContent {
		t.Fatalf("stop = %d", code)
	}
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, r, fmtID(conv, "t2"))
	if err := e.svc.Answer(context.Background(), e.owner.id, conv, q.ID, true); err == nil {
		t.Fatal("an answer was sent for a turn that may be stopped, with the question list unread")
	}
	if n.count(http.MethodPost, "/permissions/answer") != 0 {
		t.Fatal("the answer reached the computer")
	}
}

func TestAnAnswerIsNotSentForATurnThatStoppedDuringTheLookup(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	finish := e.askingTurn(n, conv)
	defer finish()
	q := questionOf(t, e, e.owner.id, conv)
	n.mu.Lock()
	n.tamper = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/permissions") {
			if _, err := e.db.Exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped', done_status = 'stopped' WHERE execution = ?`, fmtID(conv, "t1")); err != nil {
				t.Error(err)
			}
		}
		return false
	}
	n.mu.Unlock()
	if err := e.svc.Answer(context.Background(), e.owner.id, conv, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an answer was accepted for a turn that stopped during the lookup: %v", err)
	}
	if n.count(http.MethodPost, "/permissions/answer") != 0 {
		t.Fatal("the answer reached the computer")
	}
}
