//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func codexTurns(t *testing.T, e *turnEnv) int {
	t.Helper()
	n := 0
	for _, c := range clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Codex)) {
		if len(c.Args) > 0 && c.Args[0] == "exec" {
			n++
		}
	}
	return n
}

func TestAFallbackRefusesAModelThatAMentionChangedSinceTheTurnStarted(t *testing.T) {
	e, conv, models := switchEnv(t, true)
	models.mention()
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusFailed || d.Limited || !strings.Contains(d.Text, "usage limit") {
		t.Fatalf("done = %+v", d)
	}
	if n := codexTurns(t, e); n != 0 {
		t.Fatalf("Codex started %d turns although the model had changed since the turn began", n)
	}
	if rev, refused := models.current(); len(models.list()) != 0 || rev != startRevision+1 || refused != 0 {
		t.Fatalf("model writes %v, revision %d, refused %d: the mention's model must stay and no write be tried", models.list(), rev, refused)
	}
}

func TestAFallbackWhoseWriteIsRefusedStopsTheTurnItStarted(t *testing.T) {
	e, conv, models := switchEnv(t, true)
	models.afterRead = models.mention
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusFailed || d.Limited || !strings.Contains(d.Text, "usage limit") {
		t.Fatalf("done = %+v", d)
	}
	if rev, refused := models.current(); len(models.list()) != 0 || rev != startRevision+1 || refused != 1 {
		t.Fatalf("model writes %v, revision %d, refused %d: the refused write must change nothing", models.list(), rev, refused)
	}
	next, ok := e.worker.Turn(fmt.Sprintf("c%d-t1-s1", conv))
	if !ok {
		t.Fatal("the replacement turn never started, so the write's own guard was not reached")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for seen := 0; ; {
		events, finished, err := next.Wait(ctx, seen)
		if err != nil {
			t.Fatal("the replacement turn was left running after its model write was refused")
		}
		if finished {
			if last := events[len(events)-1]; last.Status != cliworker.StatusStopped {
				t.Fatalf("replacement ended %+v, want stopped", last)
			}
			return
		}
		seen = events[len(events)-1].Seq
	}
}

func TestAStartOnAnotherCLIRefusesAModelThatAMentionChanged(t *testing.T) {
	e := newTurnEnv(t)
	models := &modelCalls{revision: startRevision}
	e.svc.SetModelWriter(models.writer())
	e.owner.connect(cliworker.Claude)
	e.owner.connect(cliworker.Codex)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	resets := time.Now().Add(2 * time.Hour)
	if err := e.svc.recordLimits(t.Context(), e.pinOf(e.owner.id, cliworker.Claude), []cliworker.Limit{{Window: "five_hour", Status: "rejected", ResetsAt: &resets}}); err != nil {
		t.Fatal(err)
	}
	conv := e.conversation(e.owner)

	models.mention()
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "model changed") {
		t.Fatalf("done = %+v", d)
	}
	if _, started := e.worker.Turn(fmt.Sprintf("c%d-t1", conv)); started {
		t.Fatal("a turn was started on another CLI for a model a mention had changed")
	}
	if n := codexTurns(t, e); n != 0 || len(models.list()) != 0 {
		t.Fatalf("Codex ran %d turns and the model was written %v after a mention changed it", n, models.list())
	}

	other := e.conversation(e.owner)
	rev := int64(startRevision + 1)
	events := e.turn(other, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello", ModelRevision: &rev})
	if d := done(events); d.Status != cliworker.StatusOK || len(models.list()) != 1 || models.list()[0] != cliworker.Codex {
		t.Fatalf("a start on the revision the turn read: done %+v, writes %v", d, models.list())
	}
}

func chainEnv(t *testing.T) (*turnEnv, int64, *modelCalls) {
	t.Helper()
	e, conv, models := switchEnv(t, true)
	e.owner.connect(cliworker.Grok)
	limit := clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"}
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), limit)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}, {"account": "grok"}}})
	return e, conv, models
}

func TestAChainOfSwitchesIsNeverRefusedByItsOwnEarlierWrites(t *testing.T) {
	e, conv, models := chainEnv(t)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	rev, refused := models.current()
	if got := models.list(); len(got) != 2 || got[0] != cliworker.Codex || got[1] != cliworker.Grok || rev != startRevision+2 || refused != 0 {
		t.Fatalf("writes %v, revision %d, refused %d; want codex then grok, two accepted writes", got, rev, refused)
	}
}

func TestAReattachedChainRecoversTheRevisionOfItsOwnEarlierWrites(t *testing.T) {
	e, conv, models := chainEnv(t)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{SleepMS: 1500, Fail: "You've hit your usage limit · resets 3pm"})
	id := fmt.Sprintf("c%d-t1", conv)
	body := turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{})
	go func() {
		defer close(first)
		e.postWith(ctx, conv, "/cli/turn", body)
	}()
	eventually(t, "the switch to Codex", func() bool { _, ok := e.worker.Turn(id + "-s1"); return ok })
	cancel()
	<-first

	d := done(e.turn(conv, body))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("reattached: done = %+v", d)
	}
	rev, refused := models.current()
	if got := models.list(); len(got) != 2 || got[1] != cliworker.Grok || rev != startRevision+2 || refused != 0 {
		t.Fatalf("writes %v, revision %d, refused %d; want codex then grok, none refused", got, rev, refused)
	}
}

func modelWriteRows(t *testing.T, e *turnEnv) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM cli_model_writes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func limitClaude(t *testing.T, e *turnEnv) {
	t.Helper()
	resets := time.Now().Add(2 * time.Hour)
	if err := e.svc.recordLimits(t.Context(), e.pinOf(e.owner.id, cliworker.Claude), []cliworker.Limit{{Window: "five_hour", Status: "rejected", ResetsAt: &resets}}); err != nil {
		t.Fatal(err)
	}
}

func TestAReattachedChainDoesNotCountAReplacementWhoseModelWriteNeverCompleted(t *testing.T) {
	e, conv, models := chainEnv(t)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{SleepMS: 1500, Fail: "You've hit your usage limit · resets 3pm"})
	models.failSet = errors.New("the runtime went away")
	id := fmt.Sprintf("c%d-t1", conv)
	body := turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{})
	go func() {
		defer close(first)
		e.postWith(ctx, conv, "/cli/turn", body)
	}()
	eventually(t, "the replacement on Codex", func() bool { _, ok := e.worker.Turn(id + "-s1"); return ok })
	eventually(t, "the model write that failed", func() bool { return !models.failPending() })
	cancel()
	<-first
	if n := modelWriteRows(t, e); n != 0 {
		t.Fatalf("a replacement whose model write failed has %d durable model-write rows, want none", n)
	}
	models.mention()

	d := done(e.turn(conv, body))
	if d.Status != cliworker.StatusFailed {
		t.Fatalf("reattached: done = %+v", d)
	}
	if _, started := e.worker.Turn(id + "-s2"); started {
		t.Fatal("the chain switched on to Grok on a revision that a mention had passed")
	}
	if rev, _ := models.current(); len(models.list()) != 0 || rev != startRevision+1 {
		t.Fatalf("model writes %v, revision %d: the mention's model must be left alone", models.list(), rev)
	}
}

func TestAStartWhoseModelWriteIsRefusedStopsTheTurnItStarted(t *testing.T) {
	e := newTurnEnv(t)
	models := &modelCalls{revision: startRevision}
	e.svc.SetModelWriter(models.writer())
	e.owner.connect(cliworker.Claude)
	e.owner.connect(cliworker.Codex)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	limitClaude(t, e)
	conv := e.conversation(e.owner)
	models.afterRead = models.mention

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "model changed") {
		t.Fatalf("done = %+v", d)
	}
	if rev, refused := models.current(); len(models.list()) != 0 || rev != startRevision+1 || refused != 1 {
		t.Fatalf("model writes %v, revision %d, refused %d: the refused write must change nothing", models.list(), rev, refused)
	}
	turn, ok := e.worker.Turn(fmt.Sprintf("c%d-t1", conv))
	if !ok {
		t.Fatal("the turn never started, so the write's own guard was not reached")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for seen := 0; ; {
		events, finished, err := turn.Wait(ctx, seen)
		if err != nil {
			t.Fatal("the turn was left running after its model write was refused")
		}
		if finished {
			if last := events[len(events)-1]; last.Status == cliworker.StatusOK {
				t.Fatalf("the turn ran to the end on a model the conversation no longer has: %+v", last)
			}
			return
		}
		seen = events[len(events)-1].Seq
	}
}

func TestATurnWithoutAModelRevisionIsRefused(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	code, _, _ := e.post(conv, "/cli/turn", map[string]any{"turn": "t1", "cli": "claude", "model": "default", "prompt": "hi"})
	if code != http.StatusBadRequest {
		t.Fatalf("a turn with no model revision = %d, want 400", code)
	}
}

func TestAReattachedChainRefusesAReplacementStartedBeforeAMentionsWrite(t *testing.T) {
	e, conv, models := switchEnv(t, true)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{SleepMS: 1500})
	models.failSet = errors.New("the runtime went away")
	id := fmt.Sprintf("c%d-t1", conv)
	body := turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}

	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{})
	go func() {
		defer close(first)
		e.postWith(ctx, conv, "/cli/turn", body)
	}()
	eventually(t, "the replacement on Codex", func() bool { _, ok := e.worker.Turn(id + "-s1"); return ok })
	eventually(t, "the model write that failed", func() bool { return !models.failPending() })
	cancel()
	<-first
	if n := modelWriteRows(t, e); n != 0 {
		t.Fatalf("%d durable model-write rows, want none for a write that did not complete", n)
	}
	models.mention()

	d := done(e.turn(conv, body))
	if d.Status == cliworker.StatusOK {
		t.Fatalf("a replacement that started before a mention's model write was released: %+v", d)
	}
	if rev, _ := models.current(); len(models.list()) != 0 || rev != startRevision+1 {
		t.Fatalf("model writes %v, revision %d: the mention's model must be left alone", models.list(), rev)
	}
	replacement, ok := e.worker.Turn(id + "-s1")
	if !ok {
		t.Fatal("the replacement turn is gone")
	}
	waitCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	for seen := 0; ; {
		events, finished, err := replacement.Wait(waitCtx, seen)
		if err != nil {
			t.Fatal("the stale replacement was left running")
		}
		if finished {
			if last := events[len(events)-1]; last.Status == cliworker.StatusOK {
				t.Fatalf("the stale replacement ran to the end: %+v", last)
			}
			return
		}
		seen = events[len(events)-1].Seq
	}
}

func TestAFallbackToAnotherAccountOfTheSameCLIRefusesAModelThatAMentionChanged(t *testing.T) {
	e, conv, models := switchEnv(t, true)
	e.owner.connectAccount("claude-2")
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	models.mention()

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "usage limit") {
		t.Fatalf("done = %+v", d)
	}
	if n := len(turnCalls(t, e.dirs(e.owner.id).ConfigOf(cliworker.Claude, "2"))); n != 0 {
		t.Fatalf("the second Claude account started %d turns although the model had changed since the turn began", n)
	}
}
