//go:build unix

package cliworker_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func endedAnswer(t *testing.T, h *nodeHarness, id string, after int) (cliworker.Event, error) {
	t.Helper()
	guard := cliworker.NewNodeEventGuard(cliworker.Claude, "", "", nil)
	events, done, err := newNodeAPI(t, h).client.NodeEvents(t.Context(), nacct(1), id, after, guard)
	if err != nil {
		return cliworker.Event{}, err
	}
	if !done || len(events) == 0 {
		t.Fatalf("not over: %v %+v", done, events)
	}
	return last(events), nil
}

func isStopped(e cliworker.Event) bool {
	return e.Type == cliworker.EventDone && e.Status == cliworker.StatusStopped && e.Text == cliworker.StoppedOnComputer
}

func longTurn(t *testing.T, h *nodeHarness, id string) *cliworker.Turn {
	t.Helper()
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 600000})
	turn := h.start(t, nspec(id, 1, cliworker.Claude, "hi"))
	return turn
}

func TestATurnAPersonEndedIsStoppedAlsoForTheNextNode(t *testing.T) {
	h := newNode(t, nil)
	turn := longTurn(t, h, "c1-long")
	began := time.Now()
	h.w.EndTurns()
	if took := time.Since(began); took > 9*time.Second {
		t.Fatalf("with no server to hear it, ending took %s", took)
	}
	if events, done, _ := turn.Events(0); !done || !isStopped(last(events)) {
		t.Fatalf("the turn goes on or says something else: %+v", events)
	}
	if _, err := h.w.StartNode(nspec("c1-next", 1, cliworker.Claude, "hi")); !errors.Is(err, cliworker.ErrClosed) {
		t.Fatalf("new work while the person's end goes on: %v", err)
	}
	h.w.Close()
	next := newNodeAt(t, h.state, h.work, nil)
	for _, after := range []int{0, 3, 512} {
		e, err := endedAnswer(t, next, "c1-long", after)
		if err != nil || !isStopped(e) || e.Seq != after+1 {
			t.Fatalf("after %d: %+v, %v", after, e, err)
		}
	}
	if _, err := next.w.StartNode(nspec("c1-long", 1, cliworker.Claude, "hi")); !errors.Is(err, cliworker.ErrStopped) {
		t.Fatalf("the ended turn starts again: %v", err)
	}
	if _, err := endedAnswer(t, next, "c1-other", 0); !errors.Is(err, cliworker.ErrNotFound) {
		t.Fatalf("a turn nobody ended: %v", err)
	}
}

func TestATurnThatACloseCutOffIsUnknownToTheNextNode(t *testing.T) {
	h := newNode(t, nil)
	longTurn(t, h, "c1-long")
	h.w.Close()
	if _, err := endedAnswer(t, newNodeAt(t, h.state, h.work, nil), "c1-long", 0); !errors.Is(err, cliworker.ErrNotFound) {
		t.Fatalf("a crash or a logout is taken for the person's end: %v", err)
	}
}

func TestEndingWaitsUntilAServerThatListensHasHeard(t *testing.T) {
	h := newNode(t, nil)
	longTurn(t, h, "c1-long")
	heard := make(chan cliworker.Event, 1)
	api := newNodeAPI(t, h)
	go func() {
		guard := cliworker.NewNodeEventGuard(cliworker.Claude, nspec("c1-long", 1, cliworker.Claude, "").Session, "", nil)
		for after := 0; ; {
			events, done, upTo, err := api.client.NodeEventsUpTo(t.Context(), nacct(1), "c1-long", after, guard)
			if err != nil {
				close(heard)
				return
			}
			if after = upTo; done {
				heard <- last(events)
				return
			}
		}
	}()
	h.w.EndTurns()
	select {
	case e := <-heard:
		if !isStopped(e) {
			t.Fatalf("the server heard %+v", e)
		}
	default:
		t.Fatal("the node went on before the server had heard")
	}
}

func TestADamagedOrOldListOfEndedTurnsEndsNothing(t *testing.T) {
	for name, data := range map[string]string{
		"not JSON": "{", "of another user": `{"turns":[{"user":2,"turn":"c1-long","until":99999999999999}]}`,
		"over": `{"turns":[{"user":1,"turn":"c1-long","until":1}]}`, "empty": "",
	} {
		state := t.TempDir()
		if err := os.WriteFile(filepath.Join(state, "ended-turns.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		h := newNodeAt(t, state, t.TempDir(), nil)
		h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
		if done := last(h.run(t, nspec("c1-long", 1, cliworker.Claude, "hi"))); done.Status != cliworker.StatusOK {
			t.Errorf("%s: %+v", name, done)
		}
	}
}
