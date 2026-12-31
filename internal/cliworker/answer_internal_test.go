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
		if !added(turn, p) {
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
	if !added(turn, p) {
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

func added(t *Turn, p *pending) bool {
	_, ok := t.addPending(p, time.Minute)
	return ok
}

func TestAnAnswerAfterItsDeadlineCountsForNothing(t *testing.T) {
	turn := newBoundedTurn()
	turn.spec.AwaitsStart = true
	turn.asks = &askBudget{question: 20 * time.Millisecond, total: time.Minute}
	p := &pending{req: PermissionRequest{ID: "p", Tool: "Bash"}, answer: make(chan bool, 1)}
	if !added(turn, p) {
		t.Fatal("the question was refused")
	}
	time.Sleep(time.Until(*p.req.ExpiresAt) + time.Millisecond)
	for _, allow := range []bool{true, false} {
		if got, known := turn.claimAnswer("p", allow, time.Now().Add(time.Minute)); got != nil || !known {
			t.Fatalf("answered %v after the deadline: claimed %v, %v", allow, got, known)
		}
	}
}

func TestNoQuestionIsAnsweredOnceAnotherOfItsTurnHasExpired(t *testing.T) {
	for name, answered := range map[string]bool{"the first is still open": false, "the first was answered in time": true} {
		t.Run(name, func(t *testing.T) {
			turn := newBoundedTurn()
			turn.spec.AwaitsStart = true
			ask := func(id string, wait time.Duration) *pending {
				turn.asks = &askBudget{question: wait, total: time.Hour}
				p := &pending{req: PermissionRequest{ID: id, Tool: "Bash"}, answer: make(chan bool, 1)}
				if !added(turn, p) {
					t.Fatal("the question was refused")
				}
				return p
			}
			first, second := ask("first", 200*time.Millisecond), ask("second", time.Minute)
			until := time.Now().Add(time.Minute)
			if answered {
				if got, _ := turn.claimAnswer("first", true, until); got != first {
					t.Fatal("an answer in time was refused")
				}
			}
			time.Sleep(time.Until(*first.req.ExpiresAt) + time.Millisecond)
			got, known := turn.claimAnswer("second", true, until)
			if !known || answered != (got == second) {
				t.Fatalf("claimed %v, %v", got, known)
			}
		})
	}
}
