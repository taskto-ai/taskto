package clifiles_test

import (
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/clifiles"
)

type roomWorld struct {
	*world
	convs []int64
}

func newRoomWorld(t *testing.T, w *world) *roomWorld {
	t.Helper()
	w.put(w.alice, w.team, "a.md", "a")
	r := &roomWorld{world: w}
	w.fw.running = map[int64]bool{}
	for range 3 {
		r.end(r.open())
	}
	return r
}

func (r *roomWorld) open() int64 {
	r.t.Helper()
	c := r.conversation(r.alice)
	r.convs = append(r.convs, c)
	r.now = r.now.Add(time.Hour)
	r.next(c)
	return c
}

func (r *roomWorld) next(conversation int64) {
	r.t.Helper()
	if p := r.svc.Prepare(bg, clifiles.Turn{Conversation: conversation, User: r.alice, Workspace: r.ws}); !p.Available {
		r.t.Fatalf("prepared = %+v", p)
	}
}

func (r *roomWorld) end(convs ...int64) {
	r.t.Helper()
	r.stop(convs...)
	for _, c := range convs {
		if sum := r.svc.Finish(bg, clifiles.Turn{Conversation: c, User: r.alice, Workspace: r.ws}); sum.Unavailable != "" {
			r.t.Fatalf("summary = %+v", sum)
		}
	}
}

func (r *roomWorld) run(convs ...int64) {
	r.fw.mu.Lock()
	defer r.fw.mu.Unlock()
	for _, c := range convs {
		r.fw.running[c] = true
	}
}

func (r *roomWorld) stop(convs ...int64) {
	r.fw.mu.Lock()
	defer r.fw.mu.Unlock()
	for _, c := range convs {
		delete(r.fw.running, c)
	}
}

func (r *roomWorld) left(want ...int64) {
	r.t.Helper()
	if got := r.foldersOf(r.convs); !slices.Equal(got, want) {
		r.t.Fatalf("folders of %v are left, want %v, of %v", got, want, r.convs)
	}
}

func TestARunningTurnKeepsItsFolderAndItsEditsWhenRoomIsNeeded(t *testing.T) {
	r := newRoomWorld(t, newWorld(t, nil))
	first := r.convs[0]
	r.run(first)
	r.fw.edit(first, "Team/a.md", "half")
	r.open()
	r.left(first, r.convs[2], r.convs[3])
	if got, _ := r.content(r.alice, r.team, "a.md"); got != "a" {
		t.Fatalf("a running turn's half made edit was saved: %q", got)
	}
	r.fw.edit(first, "Team/a.md", "whole")
	r.end(first)
	if got, _ := r.content(r.alice, r.team, "a.md"); got != "whole" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestWithEveryFolderInUseATurnStillStartsAndALaterOneMeetsTheLimitAgain(t *testing.T) {
	r := newRoomWorld(t, newWorld(t, nil))
	r.run(r.convs...)
	r.open()
	r.left(r.convs...)
	r.end(r.convs...)
	r.open()
	r.left(r.convs[2:]...)
}

func TestATurnThatNeverFinishedDoesNotKeepItsFolder(t *testing.T) {
	r := newRoomWorld(t, newWorld(t, nil))
	first := r.convs[0]
	r.run(first)
	r.fw.edit(first, "Team/a.md", "left by a crash")
	r.svc = r.rebuild(r.policy)
	r.open()
	r.left(first, r.convs[2], r.convs[3])
	r.stop(first)
	r.open()
	r.left(r.convs[2:]...)
	if got, _ := r.content(r.alice, r.team, "a.md"); got != "left by a crash" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestAFolderGivenToATurnIsNotTakenBeforeTheTurnReachesTheWorker(t *testing.T) {
	r := newRoomWorld(t, newWorld(t, nil))
	r.run(r.convs[1:]...)
	first := r.convs[0]
	r.now = r.now.Add(time.Hour)
	r.next(first)
	r.now = r.now.Add(9*time.Minute - time.Hour)
	r.open()
	r.left(r.convs...)
	r.now = r.now.Add(time.Minute)
	r.end(r.convs[3])
	r.open()
	r.left(r.convs[1], r.convs[2], r.convs[4])
	if sum := r.svc.Finish(bg, clifiles.Turn{Conversation: first, User: r.alice, Workspace: r.ws}); sum.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("a turn whose folder was taken is told %+v", sum)
	}
}

func TestATurnThatStartsWhileItsFolderIsSavedForRoomKeepsIt(t *testing.T) {
	r := newRoomWorld(t, newWorld(t, nil))
	first := r.convs[0]
	r.fw.onCollect = func() {
		r.fw.onCollect = nil
		r.fw.running[first] = true
	}
	r.open()
	r.left(first, r.convs[2], r.convs[3])
	r.fw.edit(first, "Team/a.md", "edited")
	r.end(first)
	if got, _ := r.content(r.alice, r.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestNoEditsAreGivenUpBecauseATurnStartedMeanwhile(t *testing.T) {
	f := &failingSaves{}
	r := newRoomWorld(t, newWorld(t, func(o *clifiles.Options) { f.Knowledge, o.Knowledge = o.Knowledge, f }))
	for _, c := range r.convs {
		r.fw.edit(c, "Team/a.md", "edited")
	}
	f.fails = true
	collects := 0
	r.fw.onCollect = func() {
		if collects++; collects == 3 {
			r.fw.running[r.convs[0]] = true
		}
	}
	r.open()
	r.left(r.convs...)
}

func TestAFolderBeingPreparedIsNotCountedAsFreed(t *testing.T) {
	p := &puttingWorker{}
	r := newRoomWorld(t, newWorld(t, func(o *clifiles.Options) { p.Worker, o.Worker = o.Worker, p }))
	first := r.convs[0]
	r.now = r.now.Add(time.Minute)
	p.put = func(conversation int64, _ []string) error {
		if conversation == first {
			p.put = nil
			r.open()
		}
		return nil
	}
	r.svc.Prepare(bg, clifiles.Turn{Conversation: first, User: r.alice, Workspace: r.ws})
	r.left(first, r.convs[2], r.convs[3])
}

func TestAFolderOnAComputerThatIsOffIsNotCountedAsFreed(t *testing.T) {
	n := newNodeWorld(t)
	n.put(n.world.alice, n.team, "a.md", "a")
	n.svc.Prepare(bg, n.onNode())
	n.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	r := newRoomWorld(t, n.world)
	r.left(r.convs[1:]...)
	if n.rowCount(n.conv) == 0 {
		t.Fatal("the folder of a computer that is off was forgotten")
	}
}

func TestEditsAreNotGivenUpBecauseOtherFoldersAreInUse(t *testing.T) {
	f := &failingSaves{}
	r := newRoomWorld(t, newWorld(t, func(o *clifiles.Options) { f.Knowledge, o.Knowledge = o.Knowledge, f }))
	unsaved := r.convs[0]
	r.run(r.convs[1:]...)
	r.fw.edit(unsaved, "Team/a.md", "edited")
	f.fails = true
	r.open()
	r.left(r.convs...)
	r.stop(r.convs...)
	f.fails = false
	r.open()
	r.left(r.convs[2:]...)
	if got, _ := r.content(r.alice, r.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestAFolderWhoseTurnJustFinishedCanMakeRoom(t *testing.T) {
	r := newRoomWorld(t, newWorld(t, nil))
	for _, c := range r.convs {
		r.next(c)
		r.end(c)
	}
	r.now = r.now.Add(time.Second - time.Hour)
	r.open()
	r.left(r.convs[1:]...)
}
