package main

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

func runningNow(ending, jobs int) *nodeactivity.Report {
	ends := []nodeactivity.Kind{nodeactivity.Turn, nodeactivity.SignIn, nodeactivity.Terminal, nodeactivity.Browser}
	items := []nodeactivity.Item{}
	for i := range ending {
		items = append(items, nodeactivity.Item{Kind: ends[i%len(ends)]})
	}
	for range jobs {
		items = append(items, nodeactivity.Item{Kind: nodeactivity.Job})
	}
	return &nodeactivity.Report{Running: items}
}

type fakeQuit struct {
	*quitting
	work    int
	jobs    int
	asked   chan *nodeactivity.Report
	answers chan bool
	quits   chan struct{}
}

func newFakeQuit(work int) *fakeQuit {
	f := &fakeQuit{work: work, asked: make(chan *nodeactivity.Report, 5), answers: make(chan bool), quits: make(chan struct{}, 5)}
	f.quitting = &quitting{
		running: func() *nodeactivity.Report { return runningNow(f.work, f.jobs) },
		ask:     func(running *nodeactivity.Report) bool { f.asked <- running; return <-f.answers },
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
		if running := <-busy.asked; atWork(running) != 2 {
			t.Fatalf("the question is about %+v", running)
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

func TestTheQuestionSaysWhatEndsAndWhatKeepsRunning(t *testing.T) {
	const (
		stopIt     = " and taskto can't stop it while this computer is offline. If it shouldn't go on, stop it first."
		stopThem   = " and taskto can't stop them while this computer is offline. If they shouldn't go on, stop them first."
		pareUma    = " e o taskto não consegue pará-la enquanto este computador estiver offline. Se ela não deve continuar, pare-a antes."
		pareVarias = " e o taskto não consegue pará-las enquanto este computador estiver offline. Se elas não devem continuar, pare-as antes."
	)
	for _, c := range []struct {
		language     string
		ending, jobs int
		want         string
	}{
		{english, 1, 0, "1 activity is running on this computer. Quitting ends it and takes this computer offline."},
		{english, 3, 0, "3 activities are running on this computer. Quitting ends them and takes this computer offline."},
		{english, 0, 1, "1 background job is running on this computer. It keeps running after you quit," + stopIt},
		{english, 0, 2, "2 background jobs are running on this computer. They keep running after you quit," + stopThem},
		{english, 1, 1, "1 activity is running on this computer. Quitting ends it and takes this computer offline.\n\n1 background job keeps running," + stopIt},
		{english, 3, 2, "3 activities are running on this computer. Quitting ends them and takes this computer offline.\n\n2 background jobs keep running," + stopThem},
		{english, nodeactivity.MaxItems - 1, 1, "31+ activities are running on this computer. Quitting ends them and takes this computer offline.\n\n1 background job keeps running," + stopIt},
		{portuguese, 1, 0, "1 atividade está em execução neste computador. Sair encerra essa atividade e deixa este computador offline."},
		{portuguese, 3, 0, "3 atividades estão em execução neste computador. Sair encerra essas atividades e deixa este computador offline."},
		{portuguese, 0, 1, "1 tarefa em segundo plano está em execução neste computador. Ela continua depois que você sair," + pareUma},
		{portuguese, 0, 2, "2 tarefas em segundo plano estão em execução neste computador. Elas continuam depois que você sair," + pareVarias},
		{portuguese, 1, 1, "1 atividade está em execução neste computador. Sair encerra essa atividade e deixa este computador offline.\n\n1 tarefa em segundo plano continua em execução," + pareUma},
		{portuguese, 3, 2, "3 atividades estão em execução neste computador. Sair encerra essas atividades e deixa este computador offline.\n\n2 tarefas em segundo plano continuam em execução," + pareVarias},
	} {
		if text := wordsIn(c.language).quitQuestion(runningNow(c.ending, c.jobs)); text != c.want {
			t.Errorf("%s, %d that end and %d jobs:\n%q\nwant\n%q", c.language, c.ending, c.jobs, text, c.want)
		}
	}
}

func TestQuitAsksWhenOnlyJobsRun(t *testing.T) {
	busy := newFakeQuit(0)
	busy.jobs = 1
	done := make(chan struct{})
	go func() { defer close(done); busy.request() }()
	select {
	case running := <-busy.asked:
		if jobsOf(running) != 1 {
			t.Errorf("the question is about %+v", running)
		}
		busy.answers <- false
	case <-busy.quits:
		t.Fatal("it quit without a question")
	}
	<-done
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
