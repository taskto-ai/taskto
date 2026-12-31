package cliworker

import "testing"

func TestAnAnswerIsClaimedOnceAndNotOnceTheTurnIsStopping(t *testing.T) {
	turn := &Turn{cancel: func() {}, changed: make(chan struct{}), ended: make(chan struct{})}
	asked := func(id string) *pending {
		p := &pending{req: PermissionRequest{ID: id, Tool: "Bash"}, answer: make(chan bool, 1)}
		if !turn.addPending(p) {
			t.Fatal("the question was refused")
		}
		return p
	}
	first := asked("p1")
	if got, _ := turn.claimAnswer("p1", false); got != first {
		t.Fatalf("the first answer claimed %v", got)
	}
	if got, known := turn.claimAnswer("p1", true); got != nil || !known {
		t.Fatalf("a second answer claimed %v, %v", got, known)
	}
	if allow := <-first.answer; allow {
		t.Fatal("the second answer replaced the first")
	}
	asked("p2")
	turn.mu.Lock()
	turn.stopping = true
	turn.mu.Unlock()
	if got, known := turn.claimAnswer("p2", true); got != nil || !known {
		t.Fatalf("an answer to a stopping turn claimed %v, %v", got, known)
	}
}
