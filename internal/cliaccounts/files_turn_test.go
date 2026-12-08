//go:build unix

package cliaccounts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

type fakeFiles struct {
	mu       sync.Mutex
	prepared []clifiles.Turn
	finished chan clifiles.Turn
	prepare  clifiles.Prepared
	finish   cliworker.FilesSummary
	onPrep   func()
	released chan int64
	async    chan int64
	saved    []bool
}

func newFakeFiles() *fakeFiles {
	return &fakeFiles{finished: make(chan clifiles.Turn, 8), released: make(chan int64, 8), async: make(chan int64, 8)}
}

func (f *fakeFiles) Release(_ context.Context, conversation int64, save bool) error {
	f.mu.Lock()
	f.saved = append(f.saved, save)
	f.mu.Unlock()
	f.released <- conversation
	return nil
}

func (f *fakeFiles) ReleaseAsync(conversation int64) { f.async <- conversation }

func (f *fakeFiles) Prepare(_ context.Context, t clifiles.Turn) clifiles.Prepared {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepared = append(f.prepared, t)
	if f.onPrep != nil {
		f.onPrep()
	}
	return f.prepare
}

func (f *fakeFiles) Finish(_ context.Context, t clifiles.Turn) cliworker.FilesSummary {
	f.finished <- t
	return f.finish
}

func (f *fakeFiles) turns() []clifiles.Turn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]clifiles.Turn(nil), f.prepared...)
}

func filesOf(events []cliworker.Event) []cliworker.FilesSummary {
	var out []cliworker.FilesSummary
	for _, e := range events {
		if e.Type == cliworker.EventFiles && e.Files != nil {
			out = append(out, *e.Files)
		}
	}
	return out
}

func TestATurnIsToldWhereTheFilesAreAndTheConversationGetsWhatWasPrepared(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true, Summary: cliworker.FilesSummary{LeftOut: []cliworker.FilesSkip{{Space: 2, Path: "big.bin", Reason: "too_large"}}}}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "f1", CLI: "claude", Model: "default", Prompt: "hello"})
	d := done(events)
	if !strings.Contains(d.Text, "files/ in your working directory") || !strings.Contains(d.Text, `"big.bin"`) || !strings.HasSuffix(d.Text, "hello") {
		t.Fatalf("the CLI's prompt = %q", d.Text)
	}
	got := filesOf(events)
	if len(got) != 1 || len(got[0].LeftOut) != 1 || got[0].LeftOut[0].Path != "big.bin" {
		t.Fatalf("files events = %+v", got)
	}
	turns := ff.turns()
	if len(turns) != 1 || turns[0].Conversation != conv || turns[0].User != e.owner.id || turns[0].Workspace != e.ws || turns[0].Agent != "Claude Code" {
		t.Fatalf("prepared for %+v", turns)
	}
}

func TestATurnWithNoFilesSaysSoAndKeepsTheSummaryOfWhy(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Summary: cliworker.FilesSummary{Unavailable: clifiles.ReasonShared}}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "f2", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := done(events); !strings.Contains(d.Text, "not in files/") {
		t.Fatalf("the CLI's prompt = %q", d.Text)
	}
	if got := filesOf(events); len(got) != 1 || got[0].Unavailable != clifiles.ReasonShared {
		t.Fatalf("files events = %+v", got)
	}
}

func TestTheChangesSavedAfterATurnAreAnEventBeforeItsEnd(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true}
	ff.finish = cliworker.FilesSummary{Changes: []cliworker.FilesChange{{Space: 2, Path: "a.md", Outcome: "saved"}}}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "f3", CLI: "claude", Model: "default", Prompt: "hello"})
	got := filesOf(events)
	if len(got) != 1 || got[0].Changes[0].Path != "a.md" {
		t.Fatalf("files events = %+v", got)
	}
	last := len(events) - 1
	if events[last].Type != cliworker.EventDone || events[last-1].Type != cliworker.EventFiles {
		t.Fatalf("the summary isn't right before the end: %+v", events)
	}
	if turn := <-ff.finished; turn.Conversation != conv {
		t.Fatalf("finished %+v", turn)
	}
}

func TestATurnTheClientLeftStillSavesItsFiles(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{SleepMS: 600})
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	rev := int64(startRevision)
	raw, _ := json.Marshal(turnBody{Turn: "left", CLI: "codex", Model: "default", Prompt: "hi", ModelRevision: &rev})
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/cli/turn", bytes.NewReader(raw))
	r.Header.Set("Authorization", fmt.Sprintf("Bearer conv-%d", conv))
	served := make(chan struct{})
	go func() {
		defer close(served)
		e.tools.ServeHTTP(httptest.NewRecorder(), r)
	}()
	eventually(t, "the turn didn't start", func() bool {
		_, ok := e.worker.Turn(fmt.Sprintf("c%d-left", conv))
		return ok
	})
	cancel()
	<-served
	if turn := <-ff.finished; turn.Conversation != conv {
		t.Fatalf("finished %+v", turn)
	}
}

func TestATurnOnAComputerNeverPreparesTheServersFolder(t *testing.T) {
	e := newTurnEnv(t)
	ff := newFakeFiles()
	e.svc.SetFiles(ff)
	note := e.svc.prepareFiles(context.Background(), conversations.Principal{Conversation: 1, User: e.owner.id, Workspace: e.ws}, "c1-x", cliworker.Claude, true)
	if !strings.Contains(note, "not in files/") || len(ff.turns()) != 0 {
		t.Fatalf("note = %q, prepared %d", note, len(ff.turns()))
	}
	e.svc.mu.Lock()
	sum := e.svc.preparedFiles["c1-x"]
	e.svc.mu.Unlock()
	if sum.Unavailable != clifiles.ReasonComputer {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestAServiceWithoutFilesAddsNoNoteAndNoEvent(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "f4", CLI: "claude", Model: "default", Prompt: "hello"})
	if d := done(events); d.Text != "echo: hello" || len(filesOf(events)) != 0 {
		t.Fatalf("done = %+v, files %+v", d, filesOf(events))
	}
}

func TestTheWorkerOfALocalServiceKeepsAFolderOfFiles(t *testing.T) {
	e := newTurnEnv(t)
	if e.svc.FilesWorker() == nil {
		t.Fatal("a service with a local worker has no folder of files")
	}
}

func receive[T any](t *testing.T, ch chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("nothing: %s", what)
		panic("unreachable")
	}
}

func (e *turnEnv) liveTurn(conv int64, name string) (events chan []cliworker.Event) {
	events = make(chan []cliworker.Event, 1)
	go func() {
		events <- e.turn(conv, turnBody{Turn: name, CLI: "codex", Model: "default", Prompt: "hi"})
	}()
	eventually(e.t, "the turn didn't start", func() bool {
		_, ok := e.worker.Turn(fmt.Sprintf("c%d-%s", conv, name))
		return ok
	})
	return events
}

func TestArchivingWhileATurnRunsReleasesAtItsEndAndSavesInsteadOfFinishing(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{SleepMS: 600})
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	events := e.liveTurn(conv, "arch")
	e.svc.ReleaseFilesOnArchive(conv)
	select {
	case id := <-ff.async:
		t.Fatalf("the folder of conversation %d was released under a running turn", id)
	default:
	}
	receive(t, events, "the turn's events")
	if id := receive(t, ff.released, "the release"); id != conv {
		t.Fatalf("released %d", id)
	}
	if len(ff.saved) != 1 || !ff.saved[0] {
		t.Fatalf("saved = %v", ff.saved)
	}
	if len(ff.finished) != 0 {
		t.Fatal("the turn was finished and saved twice")
	}
	e.svc.ReleaseFilesOnArchive(conv)
	if id := receive(t, ff.async, "the release of an archive with no turn"); id != conv {
		t.Fatalf("async %d", id)
	}
}

func TestArchivingWithNoTurnReleasesAtOnce(t *testing.T) {
	e := newTurnEnv(t)
	ff := newFakeFiles()
	e.svc.SetFiles(ff)
	e.svc.ReleaseFilesOnArchive(7)
	if id := receive(t, ff.async, "the release of an archive with no turn"); id != 7 {
		t.Fatalf("async %d", id)
	}
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	if len(e.svc.filesArchived) != 0 {
		t.Fatal("an archive with no turn was remembered")
	}
}

func TestATurnThatFailsToStartForgetsItsPreparedFilesAndItsLiveMark(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	ff := newFakeFiles()
	ff.prepare = clifiles.Prepared{Available: true}
	ff.onPrep = func() {
		if _, err := e.db.Exec(`DELETE FROM cli_accounts WHERE user_id = ?`, e.owner.id); err != nil {
			t.Error(err)
		}
	}
	e.svc.SetFiles(ff)
	conv := e.conversation(e.owner)
	status, _, _ := e.post(conv, "/cli/turn", turnBody{Turn: "bad", CLI: "claude", Model: "default", Prompt: "hello"})
	if len(ff.turns()) != 1 {
		t.Fatalf("prepared %d times (status %d)", len(ff.turns()), status)
	}
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	if len(e.svc.preparedFiles) != 0 || len(e.svc.filesLive) != 0 {
		t.Fatalf("kept: %v %v", e.svc.preparedFiles, e.svc.filesLive)
	}
}
