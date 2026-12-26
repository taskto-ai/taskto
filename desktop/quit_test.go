package main

import (
	"testing"
	"time"
)

type fakeQuit struct {
	*quitting
	work    int
	asked   chan int
	answers chan bool
	quits   chan struct{}
}

func newFakeQuit(work int) *fakeQuit {
	f := &fakeQuit{work: work, asked: make(chan int, 5), answers: make(chan bool), quits: make(chan struct{}, 5)}
	f.quitting = &quitting{
		running: func() int { return f.work },
		ask:     func(running int) bool { f.asked <- running; return <-f.answers },
		quit:    func() { f.quits <- struct{}{} },
	}
	return f
}

func TestQuitAsksOnlyWhileSomethingRuns(t *testing.T) {
	idle := newFakeQuit(0)
	idle.request()
	if len(idle.asked) != 0 || len(idle.quits) != 1 {
		t.Fatalf("asked %d times, quit %d times", len(idle.asked), len(idle.quits))
	}
	busy := newFakeQuit(2)
	for i, agreed := range []bool{false, true} {
		done := make(chan struct{})
		go func() { defer close(done); busy.request() }()
		if running := <-busy.asked; running != 2 {
			t.Fatalf("the question names %d", running)
		}
		busy.answers <- agreed
		<-done
		if len(busy.quits) != i {
			t.Fatalf("after the answer %v it quit %d times", agreed, len(busy.quits))
		}
	}
}

func TestASecondQuitOpensNoSecondQuestion(t *testing.T) {
	busy := newFakeQuit(1)
	done := make(chan struct{})
	go func() { defer close(done); busy.request() }()
	<-busy.asked
	busy.request()
	if len(busy.asked) != 0 || len(busy.quits) != 0 {
		t.Fatal("the second Quit asked again or quit")
	}
	busy.answers <- true
	<-done
	if len(busy.quits) != 1 {
		t.Fatalf("it quit %d times", len(busy.quits))
	}
}

func TestAQuitFromTheSystemNeverWaitsForTheQuestion(t *testing.T) {
	busy := newFakeQuit(1)
	if !busy.allows(false) || len(busy.asked) != 0 {
		t.Fatal("the system was held up")
	}
	if busy.allows(true) {
		t.Fatal("a person's Quit ended work without a question")
	}
	<-busy.asked
	allowed := make(chan bool, 1)
	go func() { allowed <- busy.allows(false) }()
	select {
	case ok := <-allowed:
		if !ok {
			t.Fatal("the system was refused while the question was open")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the system waited for the question")
	}
	busy.answers <- false
}

func TestTheQuestionNamesHowMuchRuns(t *testing.T) {
	for language, want := range map[string][2]string{
		english:    {"1 activity is", "3 activities are"},
		portuguese: {"1 atividade está", "3 atividades estão"},
	} {
		for i, running := range []int{1, 3} {
			if text := wordsIn(language).quitQuestion(running); len(text) < len(want[i]) || text[:len(want[i])] != want[i] {
				t.Errorf("%s: %q", language, text)
			}
		}
	}
}

func TestThePanelCanQuitAndKnowsOfTheTray(t *testing.T) {
	quits, shown := make(chan struct{}), true
	panel := &Panel{quit: func() { quits <- struct{}{} }, hasTray: func() bool { return shown }}
	panel.Quit()
	<-quits
	if !panel.HasTray() {
		t.Error("the tray was not seen")
	}
	if shown = false; panel.HasTray() {
		t.Error("a tray that is gone is still reported")
	}
}
