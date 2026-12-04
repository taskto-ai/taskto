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
