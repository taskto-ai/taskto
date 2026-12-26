//go:build unix

package cliaccounts

import (
	"context"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func (n *realNode) startAgain(boot string) {
	n.t.Helper()
	n.w.Close()
	n.mu.Lock()
	n.boot = boot
	n.mu.Unlock()
	n.open()
}

func (n *realNode) outOfReach() {
	n.t.Helper()
	n.e.link().drop(n.id)
	n.mu.Lock()
	n.handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	n.mu.Unlock()
	n.srv.CloseClientConnections()
}

func runningOnNode(t *testing.T) (*turnEnv, *realNode, int64, string, chan []cliworker.Event) {
	t.Helper()
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{SleepMS: 600000})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.svc.poll = 5 * time.Millisecond
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	got := make(chan []cliworker.Event, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		_, events, _ := e.postWith(ctx, conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
		got <- events
	}()
	for end := time.Now().Add(20 * time.Second); len(n.w.Activity(n.user)) == 0 || n.count(http.MethodGet, "/turns/") == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the turn never started")
		}
	}
	return e, n, conv, id, got
}

func stoppedThere(events []cliworker.Event) bool {
	e := lastEvent(events)
	return e.Type == cliworker.EventDone && e.Status == cliworker.StatusStopped && e.Text == cliworker.StoppedOnComputer && e.Code == cliworker.StoppedOnComputerCode
}

func TestATurnThePersonEndedOnTheComputerIsStoppedAndNeverRunsAgain(t *testing.T) {
	for name, up := range map[string]bool{"the server hears it at once": true, "the server is out of reach": false} {
		t.Run(name, func(t *testing.T) {
			e, n, conv, id, got := runningOnNode(t)
			if !up {
				n.outOfReach()
			}
			n.w.EndTurns()
			if up {
				if events := <-got; !stoppedThere(events) {
					t.Fatalf("%+v", events)
				}
			}
			for _, osName := range []string{"linux", "darwin"} {
				n.setBoot("after-"+osName, osName)
				n.startAgain("after-" + osName)
				e.link().set(n.id, n.remote())
				if !up && osName == "linux" {
					if events := <-got; !stoppedThere(events) {
						t.Fatalf("%+v", events)
					}
				}
				if _, events := e.replay(conv, id); !stoppedThere(events) {
					t.Fatalf("on %s, asked again: %+v", osName, events)
				}
			}
			if ended, kind, status, _ := e.rowState(id); !ended || kind != "done" || status != "stopped" {
				t.Fatalf("the row is %v %q %q", ended, kind, status)
			}
			if n := len(n.starts()); n != 1 {
				t.Fatalf("the turn was started %d times", n)
			}
		})
	}
}

func TestATurnThatACrashOrALogoutCutOffStillRunsAgain(t *testing.T) {
	e, n, conv, id, got := runningOnNode(t)
	n.outOfReach()
	n.scenario = clitest.Scenario{}
	n.startAgain("boot2")
	e.link().set(n.id, n.remote())
	if events := <-got; hasDone(events) {
		t.Fatalf("the turn is over: %+v", events)
	}
	if _, events := e.replay(conv, id); lastEvent(events).Status != cliworker.StatusOK || len(n.starts()) != 2 {
		t.Fatalf("it did not run again: %d starts, %+v", len(n.starts()), events)
	}
}
