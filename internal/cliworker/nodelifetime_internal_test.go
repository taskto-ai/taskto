//go:build unix

package cliworker

import (
	"os"
	"testing"
	"time"
)

func TestAnAnswerThatArrivesAfterTheStopIsNotAllowed(t *testing.T) {
	w := &Worker{cfg: Config{AskTimeout: 5 * time.Second}}
	turn := &Turn{spec: TurnSpec{ID: "t", CLI: Claude}, changed: make(chan struct{}), ended: make(chan struct{}), work: os.Stdout}
	result := make(chan bool, 1)
	go func() {
		allow, _ := w.ask(turn, "Bash", "touch x")
		result <- allow
	}()
	var p *pending
	for p == nil {
		turn.mu.Lock()
		for _, q := range turn.pending {
			p = q
		}
		turn.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	turn.markStopping()
	p.answer <- true
	if allow := <-result; allow {
		t.Fatal("a question answered after the turn began to stop was allowed")
	}
}

func TestAStopMakesEveryHookDenyBeforeTheStopperHasRun(t *testing.T) {
	w := &Worker{cfg: Config{AskTimeout: 5 * time.Second}}
	turn := &Turn{spec: TurnSpec{ID: "t", CLI: Claude, Permissions: AllowAll}, cancel: func() {}, changed: make(chan struct{}), ended: make(chan struct{}), work: os.Stdout}
	turn.stop()
	if allow, _ := w.decide(turn, hookInput{Event: hookPreToolUse, Tool: "Bash"}); allow {
		t.Fatal("a hook was allowed after the turn was told to stop")
	}
}

func TestTheWorkerStartsItsHelperWithNothingButAPath(t *testing.T) {
	t.Setenv("TASKTO_NODE_CREDENTIAL", "a-value-the-helper-must-not-inherit")
	w := &Worker{cfg: Config{Helper: "/bin/true", Path: "/usr/bin:/bin"}}
	cmd := w.helperProcess()
	if len(cmd.Env) != 1 || cmd.Env[0] != "PATH=/usr/bin:/bin" {
		t.Fatalf("the helper's environment = %q", cmd.Env)
	}
}
