//go:build unix

package cliworker

import (
	"testing"
	"time"
)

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
	if got, _ := turn.claimAnswer("p1", false, time.Time{}); got != first {
		t.Fatalf("the first answer claimed %v", got)
	}
	if got, known := turn.claimAnswer("p1", true, time.Time{}); got != nil || !known {
		t.Fatalf("a second answer claimed %v, %v", got, known)
	}
	if allow := <-first.answer; allow {
		t.Fatal("the second answer replaced the first")
	}
	asked("p2")
	turn.mu.Lock()
	turn.stopping = true
	turn.mu.Unlock()
	if got, known := turn.claimAnswer("p2", true, time.Time{}); got != nil || !known {
		t.Fatalf("an answer to a stopping turn claimed %v, %v", got, known)
	}
}

func TestAnAllowForAWaitingTurnNeedsAnAuthorizationThatStillHolds(t *testing.T) {
	turn := newBoundedTurn()
	turn.spec.AwaitsStart = true
	p := &pending{req: PermissionRequest{ID: "p", Tool: "Bash"}, answer: make(chan bool, 1)}
	if !turn.addPending(p) {
		t.Fatal("the question was refused")
	}
	for name, until := range map[string]time.Time{"none": {}, "an old one": time.Now().Add(-time.Millisecond)} {
		if got, known := turn.claimAnswer("p", true, until); got != nil || !known {
			t.Fatalf("%s: claimed %v, %v", name, got, known)
		}
	}
	if got, _ := turn.claimAnswer("p", true, time.Now().Add(time.Minute)); got != p {
		t.Fatal("a valid authorization was refused")
	}
}

func TestAMarkHoldsForTwoSecondsOfTheWorkerThatMadeIt(t *testing.T) {
	w := &Worker{born: time.Now().Add(-time.Minute), markBoot: "this one"}
	now := time.Now()
	for name, c := range map[string]struct {
		mark Mark
		good bool
	}{
		"fresh":             {w.Mark(), true},
		"a second old":      {Mark{Boot: "this one", At: 59 * time.Second}, true},
		"two seconds old":   {Mark{Boot: "this one", At: 58 * time.Second}, false},
		"of another worker": {Mark{Boot: "another", At: w.Mark().At}, false},
		"from the future":   {Mark{Boot: "this one", At: time.Hour}, false},
		"none":              {Mark{}, false},
	} {
		if got := w.goodUntil(c.mark); now.Before(got) != c.good {
			t.Errorf("%s: good until %s from now", name, got.Sub(now))
		}
	}
}
