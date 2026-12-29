package main

import (
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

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

func runningNothing() *nodeactivity.Report { return nil }

type fakeQuit struct {
	*ending
	work    int
	jobs    int
	asked   chan *nodeactivity.Report
	answers chan bool
	quits   chan bool
}

func newFakeQuit(work int) *fakeQuit {
	f := &fakeQuit{work: work, asked: make(chan *nodeactivity.Report, 5), answers: make(chan bool), quits: make(chan bool, 5)}
	f.ending = &ending{
		question: &oneQuestion{},
		running:  func() *nodeactivity.Report { return runningNow(f.work, f.jobs) },
		ask:      func(running *nodeactivity.Report) bool { f.asked <- running; return <-f.answers },
		end:      func(agreed bool) { f.quits <- agreed },
	}
	return f
}

func TestQuitAsksOnlyWhileSomethingRuns(t *testing.T) {
	idle := newFakeQuit(0)
	idle.request()
	if len(idle.asked) != 0 || len(idle.quits) != 1 {
		t.Fatalf("asked %d times, quit %d times", len(idle.asked), len(idle.quits))
	}
	if <-idle.quits {
		t.Fatal("a Quit with no question counts as the person's yes")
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
	if !<-busy.quits {
		t.Fatal("the person's yes was not passed on")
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
		if text := wordsIn(c.language).endQuestion("quit", runningNow(c.ending, c.jobs)); text != c.want {
			t.Errorf("%s, %d that end and %d jobs:\n%q\nwant\n%q", c.language, c.ending, c.jobs, text, c.want)
		}
	}
}

func TestStopAsksWhatThePanelsStopAsks(t *testing.T) {
	for _, language := range []string{english, portuguese} {
		data, err := os.ReadFile("../web/src/desktopPanel/locales/" + language + "/panel.json")
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Panel struct{ Connection map[string]string }
		}
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		says := func(key, count string) string {
			return strings.NewReplacer("taskto.ai", "taskto", "’", "'", "{count}", count).Replace(file.Panel.Connection[key])
		}
		w := wordsIn(language)
		if w.say("stop_title") != says("stopTitle", "") || w.say("stop") != says("stop", "") {
			t.Errorf("%s: %q, %q", language, w.say("stop_title"), w.say("stop"))
		}
		for _, c := range []struct {
			ending, jobs int
			want         string
		}{
			{1, 0, says("stopText_one", "1")},
			{3, 0, says("stopText_other", "3")},
			{0, 1, says("stopJobs_one", "1")},
			{0, 2, says("stopJobs_other", "2")},
			{1, 1, says("stopText_one", "1") + "\n\n" + says("stopAlsoJobs_one", "1")},
			{3, 2, says("stopText_other", "3") + "\n\n" + says("stopAlsoJobs_other", "2")},
		} {
			if got := w.endQuestion("stop", runningNow(c.ending, c.jobs)); got == "" || got != c.want {
				t.Errorf("%s, %d that end and %d jobs:\n%q\nwant\n%q", language, c.ending, c.jobs, got, c.want)
			}
		}
	}
}

func TestStopFromTheTrayAsksBeforeItEndsWork(t *testing.T) {
	stopped := func(client *localClient) bool { state, _ := client.snapshot(); return state == clientStopped }
	for mode, asks := range map[string]bool{"working": true, "client": false} {
		client := fakeClient(t, mode)
		d := &desktop{client: client, panel: testPanel(t, client), tray: newTray(wordsIn(english))}
		asked, agree := 0, false
		d.endings(func(end string) func(*nodeactivity.Report) bool {
			return func(*nodeactivity.Report) bool {
				if end != "stop" {
					t.Errorf("asked about %s", end)
				}
				asked++
				return agree
			}
		})
		var clickStop func()
		d.addStop(func(label string, click func()) *application.MenuItem {
			if label != "Stop client" {
				t.Errorf("the item says %q", label)
			}
			clickStop = click
			return nil
		})
		if err := client.start(); err != nil {
			t.Fatal(err)
		}
		if asks {
			eventually(t, "the client told what it runs", func() bool { return client.doing() != nil })
			clickStop()
			if asked != 1 || stopped(client) {
				t.Fatalf("asked %d times, stopped %v", asked, stopped(client))
			}
			agree = true
		}
		clickStop()
		if !stopped(client) || (asked > 0) != asks {
			t.Fatalf("%s: asked %d times, stopped %v", mode, asked, stopped(client))
		}
		if d.stop.question != d.quit.question {
			t.Fatal("Quit and Stop can both have a question open, and one answer")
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
		busy.answers <- true
	case <-busy.quits:
		t.Fatal("it quit without a question")
	}
	<-done
	if <-busy.quits {
		t.Fatal("a yes about jobs, which go on, ends turns nobody was asked about")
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

func TestRestartQuitAndStopHaveOneQuestionBetweenThem(t *testing.T) {
	client := fakeClient(t, "working")
	d := &desktop{client: client, panel: testPanel(t, client), tray: newTray(wordsIn(english)), taskto: &tasktoWindow{}}
	asked, answers := make(chan string, 5), make(chan bool)
	var open atomic.Bool
	d.endings(func(end string) func(*nodeactivity.Report) bool {
		return func(*nodeactivity.Report) bool {
			asked <- end
			if open.Swap(true) {
				return false
			}
			defer open.Store(false)
			return <-answers
		}
	})
	d.prepareUpdates(t.TempDir(), place{}, refusedUpdate{})
	if err := client.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client told what it runs", func() bool { return client.doing() != nil })
	restart := func() { _, _ = d.panel.updates.agrees() }
	for first, begin := range map[string]func(){"quit": restart, "stop": d.stop.request} {
		done := make(chan struct{})
		go func() { defer close(done); begin() }()
		if about := <-asked; about != first {
			t.Errorf("asked about %s, want %s", about, first)
		}
		for _, other := range []func(){restart, d.quit.request, d.stop.request} {
			other()
		}
		if len(asked) != 0 || !inState(client, clientRunning)() {
			t.Fatalf("beside the question of %s another one opened, or the work ended", first)
		}
		answers <- false
		<-done
	}
}

func TestTheAppHearsAHoldAndARefusalApart(t *testing.T) {
	client := newLocalClient("", func() {})
	answer := make(chan nodeactivity.HoldReply, 1)
	client.holds, client.answer = 1, answer
	for _, line := range []string{"taskto-refuses-work uac", "taskto-held 1 yes"} {
		client.hear(line)
	}
	if client.refuses() != nodeactivity.RefusesUAC || len(answer) != 1 || logged(client) != "" {
		t.Fatalf("refuses %q, %d answers, log %q", client.refuses(), len(answer), logged(client))
	}
}

func TestOnlyThePersonsYesTellsTheNodeThatTheWorkEndsForGood(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(d *desktop)
		want string
	}{
		"Stop client":              {func(d *desktop) { d.stop.request() }, "end|closed"},
		"the panel's Stop":         {func(d *desktop) { d.panel.Stop(true) }, "end|closed"},
		"Quit":                     {func(d *desktop) { _, agreed := d.quit.answer(); d.endsForGood(agreed); d.shutdown() }, "end|closed"},
		"a Stop with no question":  {func(d *desktop) { d.panel.Stop(false) }, "closed"},
		"the system ends the app":  {func(d *desktop) { d.shutdown() }, "closed"},
		"an update by itself":      {func(d *desktop) { d.endsForGood(false); d.shutdown() }, "closed"},
		"a second Stop beside one": {func(d *desktop) { d.panel.Stop(true); d.panel.Stop(true) }, "end|closed"},
	} {
		t.Run(name, func(t *testing.T) {
			client := fakeClient(t, "orders")
			d := &desktop{client: client, panel: testPanel(t, client), tray: newTray(wordsIn(english)), taskto: &tasktoWindow{}}
			d.endings(func(string) func(*nodeactivity.Report) bool { return func(*nodeactivity.Report) bool { return true } })
			if err := client.start(); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the client told what it runs", func() bool { return client.doing() != nil })
			c.end(d)
			if got := logged(client); !strings.HasSuffix(got, "|"+c.want) || strings.Count(got, "end|") != strings.Count(c.want, "end|") {
				t.Errorf("the node was told %q, want %q", got, c.want)
			}
		})
	}
}

func TestAYesIsForgottenWhenTheClientStartsAgain(t *testing.T) {
	client := fakeClient(t, "orders")
	client.endsForGood()
	for _, agree := range []bool{true, false} {
		if err := client.start(); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the client told what it runs", func() bool { return client.doing() != nil })
		if agree {
			client.endsForGood()
		}
		client.stop()
	}
	if got := logged(client); strings.Count(got, "|end|") != 1 {
		t.Errorf("one yes was told as %q", got)
	}
}
