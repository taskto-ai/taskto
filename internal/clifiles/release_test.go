package clifiles_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/schedule"
)

const day = 24 * time.Hour

type failingSaves struct {
	clifiles.Knowledge
	fails bool
}

func (f *failingSaves) ApplyKeeping(ctx context.Context, sp access.Space, ops []knowledge.Op, unsaved knowledge.Unsaved, by knowledge.Author, message string) (knowledge.ApplyResult, error) {
	if f.fails {
		return knowledge.ApplyResult{}, errors.New("the disk answered with an error")
	}
	return f.Knowledge.ApplyKeeping(ctx, sp, ops, unsaved, by, message)
}

func newSavesWorld(t *testing.T) (*world, *failingSaves, *schedule.Service) {
	t.Helper()
	f := &failingSaves{}
	w := newWorld(t, func(o *clifiles.Options) { f.Knowledge, o.Knowledge = o.Knowledge, f })
	sch := w.scheduler()
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.bob, w.reports, "plan.md", "plan")
	w.prepare()
	return w, f, sch
}

func (w *world) dayPasses(sch *schedule.Service, days int) {
	for range days {
		w.now = w.now.Add(day)
		sch.RunDue(bg)
		w.svc.Close()
	}
}

func (w *world) keptEdit(want bool) {
	w.t.Helper()
	body, _ := w.fw.read(w.conv, "Team/a.md")
	if kept := body == "edited" && w.rowCount(w.conv) != 0 && w.jobs() == 1; kept != want {
		w.t.Fatalf("kept = %v, want %v: %q, %d rows, %d jobs", kept, want, body, w.rowCount(w.conv), w.jobs())
	}
}

func (w *world) savedEdit() {
	w.t.Helper()
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		w.t.Fatalf("a.md = %q", got)
	}
}

func TestAnIdleFolderWhoseSaveFailsIsKeptAndSavedByTheNextRun(t *testing.T) {
	w, f, sch := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	f.fails = true
	w.dayPasses(sch, 8)
	w.keptEdit(true)
	f.fails = false
	w.dayPasses(sch, 1)
	w.savedEdit()
	if w.rowCount(w.conv) != 0 || w.jobs() != 0 {
		t.Fatalf("the saved folder was kept: %d rows, %d jobs", w.rowCount(w.conv), w.jobs())
	}
}

func TestAnArchivedFolderWhoseSaveFailedIsTriedAgainTheNextDay(t *testing.T) {
	w, f, sch := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`UPDATE conversations SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.conv)
	f.fails = true
	w.svc.ReleaseAsync(w.conv)
	w.svc.Close()
	w.keptEdit(true)
	f.fails = false
	w.dayPasses(sch, 1)
	w.savedEdit()
	if w.rowCount(w.conv) != 0 {
		t.Fatal("the folder of an archived conversation waited longer than a day")
	}
}

func TestAFolderWhoseSaveKeepsFailingIsRemovedAfterAnotherWeekAndTheNextTurnSaysSo(t *testing.T) {
	w, f, sch := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	f.fails = true
	w.dayPasses(sch, 13)
	w.keptEdit(true)
	w.dayPasses(sch, 2)
	if w.rowCount(w.conv) != 0 || len(w.fw.paths(w.conv)) != 0 || w.jobs() != 0 {
		t.Fatalf("the folder never ends: %d rows, %v, %d jobs", w.rowCount(w.conv), w.fw.paths(w.conv), w.jobs())
	}
	f.fails = false
	p := w.prepare()
	if c := changeOf(t, p.Summary, "a.md"); !p.Available || c.Code != clifiles.CodeNotSaved {
		t.Fatalf("prepared = %+v", p)
	}
	if p := w.prepare(); len(p.Summary.Changes) != 0 {
		t.Fatalf("said twice: %+v", p.Summary)
	}
}

func TestAFolderThatCanNeverBeCollectedEndsTooAndTheNextTurnSaysSo(t *testing.T) {
	w, _, sch := newSavesWorld(t)
	w.fw.collectErr = errors.New("the folder can't be read")
	w.dayPasses(sch, 13)
	if w.rowCount(w.conv) == 0 {
		t.Fatal("the folder was removed before its time")
	}
	w.dayPasses(sch, 2)
	if w.rowCount(w.conv) != 0 {
		t.Fatal("the folder never ends")
	}
	w.fw.collectErr = nil
	if p := w.prepare(); !p.Available || p.Summary.Unavailable != clifiles.ReasonUnsaved {
		t.Fatalf("prepared = %+v", p)
	}
}

func TestAReleaseWhoseSaveIsRefusedStillReleasesAndTheNextTurnNamesTheFile(t *testing.T) {
	w, _, sch := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.edit(w.conv, "Reports/plan.md", "edited in a space only read")
	w.dayPasses(sch, 8)
	w.savedEdit()
	if w.rowCount(w.conv) != 0 {
		t.Fatal("a refused save kept the folder")
	}
	p := w.prepare()
	if !p.Available || len(p.Summary.Changes) != 1 || changeOf(t, p.Summary, "plan.md").Code != clifiles.CodeReadOnly {
		t.Fatalf("prepared = %+v", p)
	}
}

func (w *world) foldersOf(convs []int64) (kept []int64) {
	for _, c := range convs {
		if w.rowCount(c) != 0 {
			kept = append(kept, c)
		}
	}
	return kept
}

func TestAFolderKeptBecauseItsSaveFailedCountsForThePersonsLimit(t *testing.T) {
	w, f, _ := newSavesWorld(t)
	convs := []int64{w.conv}
	open := func() {
		c := w.conversation(w.alice)
		convs = append(convs, c)
		w.now = w.now.Add(10 * time.Minute)
		if p := w.svc.Prepare(bg, clifiles.Turn{Conversation: c, User: w.alice, Workspace: w.ws, Agent: "Claude Code"}); !p.Available {
			t.Fatalf("prepared = %+v", p)
		}
	}
	open()
	open()
	f.fails = true
	w.fw.edit(convs[0], "Team/a.md", "edited in the first")
	open()
	if got := w.foldersOf(convs); !slices.Equal(got, []int64{convs[0], convs[2], convs[3]}) {
		t.Fatalf("folders of %v are left, of %v", got, convs)
	}
	for i, c := range convs {
		w.fw.edit(c, "Team/a.md", "edited in "+string(rune('a'+i)))
	}
	open()
	if got := w.foldersOf(convs); !slices.Equal(got, convs[2:]) {
		t.Fatalf("folders of %v are left, of %v", got, convs)
	}
	f.fails = false
	if p := w.prepare(); changeOf(t, p.Summary, "a.md").Code != clifiles.CodeNotSaved {
		t.Fatalf("prepared = %+v", p)
	}
}

func TestASharedConversationNeverKeepsItsFolderBecauseASaveFailed(t *testing.T) {
	for name, collect := range map[string]error{"save": nil, "collect": errors.New("the folder can't be read")} {
		t.Run(name, func(t *testing.T) {
			w, f, _ := newSavesWorld(t)
			w.fw.edit(w.conv, "Team/a.md", "edited")
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.conv, w.bob)
			f.fails, w.fw.collectErr = true, collect
			p := w.prepare()
			if len(w.fw.paths(w.conv)) != 0 || w.rowCount(w.conv) != 0 {
				t.Fatalf("a conversation others read kept the person's files: %v", w.fw.paths(w.conv))
			}
			if p.Available || p.Summary.Unavailable != clifiles.ReasonUnsaved || len(p.Summary.Changes) != 0 {
				t.Fatalf("the people who read the conversation were told more than that something was not saved: %+v", p)
			}
			w.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, w.conv)
			f.fails, w.fw.collectErr = false, nil
			p = w.prepare()
			if collect != nil {
				if !p.Available || p.Summary.Unavailable != clifiles.ReasonUnsaved {
					t.Fatalf("prepared = %+v", p)
				}
				return
			}
			if c := changeOf(t, p.Summary, "a.md"); !p.Available || c.Code != clifiles.CodeNotSaved {
				t.Fatalf("prepared = %+v", p)
			}
		})
	}
}

func TestAComputerThatIsOffKeepsItsFolderPastTheEnd(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "a")
	w.svc.Prepare(bg, w.onNode())
	w.alice.edit(w.conv, "Team/a.md", "edited")
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	w.now = w.now.Add(30 * day)
	if err := w.svc.Release(bg, w.conv, true); !errors.Is(err, clifiles.ErrNodeOffline) {
		t.Fatalf("release = %v", err)
	}
	w.nodes.set(aliceNode, nil)
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	w.savedEdit()
}

func (w *world) purgeReports() error {
	return w.svc.ReleaseSpace(bg, w.reports, w.space(w.bob, w.reports).Generation)
}

func (w *world) noReports() {
	w.t.Helper()
	if slices.Contains(w.fw.paths(w.conv), "Reports/plan.md") || w.scalar(`SELECT count(*) FROM cli_file_copies WHERE space_id = ?`, w.reports) != 0 {
		w.t.Fatalf("the purged space left files or its row: %v", w.fw.paths(w.conv))
	}
}

func TestAPurgeRemovesOnlyItsOwnFolderAndTheOtherSpacesEditsAreSaved(t *testing.T) {
	w, f, _ := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	f.fails = true
	if err := w.purgeReports(); err != nil {
		t.Fatalf("a save that fails held the purge: %v", err)
	}
	w.noReports()
	f.fails = false
	if c := changeOf(t, w.svc.Finish(bg, w.turn()), "a.md"); c.Outcome != "saved" {
		t.Fatalf("change = %+v", c)
	}
	w.savedEdit()
}

type noLoneRemoval struct {
	clifiles.Worker
	refuse bool
}

func (n *noLoneRemoval) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, r io.Reader) (cliworker.PutResult, error) {
	if n.refuse {
		return cliworker.PutResult{}, cliworker.ErrFilesForeign
	}
	return n.Worker.FilesPut(ctx, a, conversation, lim, remove, r)
}

func TestAPurgeThatCannotRemoveItsFolderAloneSavesTheOthersForABoundedTimeAndRemovesTheWhole(t *testing.T) {
	for name, slow := range map[string]bool{"the save works": false, "the save hangs": true} {
		t.Run(name, func(t *testing.T) {
			n := &noLoneRemoval{}
			w := newWorld(t, func(o *clifiles.Options) {
				n.Worker, o.Worker = o.Worker, n
				if slow {
					o.PurgeSave = 50 * time.Millisecond
				}
			})
			w.put(w.alice, w.team, "a.md", "a")
			w.put(w.bob, w.reports, "plan.md", "plan")
			w.prepare()
			w.fw.edit(w.conv, "Team/a.md", "edited")
			if slow {
				w.fw.collectLag = time.Minute
			}
			n.refuse = true
			began := time.Now()
			if err := w.purgeReports(); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(began); took > 20*time.Second {
				t.Fatalf("a save that hangs held the purge for %s", took)
			}
			w.noReports()
			if len(w.fw.paths(w.conv)) != 0 {
				t.Fatalf("paths = %v", w.fw.paths(w.conv))
			}
			n.refuse, w.fw.collectLag = false, 0
			if !slow {
				w.savedEdit()
				return
			}
			if p := w.prepare(); p.Summary.Unavailable != clifiles.ReasonUnsaved {
				t.Fatalf("the edits were lost and nobody was told: %+v", p)
			}
		})
	}
}

type puttingWorker struct {
	clifiles.Worker
	put    func(conversation int64, remove []string) error
	remove error
	last   cliowner.Account
}

func (p *puttingWorker) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, r io.Reader) (cliworker.PutResult, error) {
	p.last = a
	if p.put != nil {
		return cliworker.PutResult{}, p.put(conversation, remove)
	}
	return p.Worker.FilesPut(ctx, a, conversation, lim, remove, r)
}

func (p *puttingWorker) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	if p.remove != nil {
		return false, p.remove
	}
	return p.Worker.FilesRemove(ctx, a, conversation)
}

func newPuttingWorld(t *testing.T) (*world, *puttingWorker) {
	t.Helper()
	p := &puttingWorker{}
	w := newWorld(t, func(o *clifiles.Options) { p.Worker, o.Worker = o.Worker, p })
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.bob, w.reports, "plan.md", "plan")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	return w, p
}

func (w *world) away(p *puttingWorker, err error) {
	p.remove, w.fw.collectErr, p.put = err, err, nil
	if err != nil {
		p.put = func(int64, []string) error { return err }
	}
}

func TestNoFolderIsGivenUpWhileTheWorkerIsAway(t *testing.T) {
	for name, force := range map[string]func(w *world){
		"room for another conversation": func(w *world) {
			for range 3 {
				w.seedOther()
			}
			w.svc.Prepare(bg, clifiles.Turn{Conversation: w.conversation(w.alice), User: w.alice, Workspace: w.ws})
		},
		"shared": func(w *world) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.conv, w.bob)
			w.prepare()
			w.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, w.conv)
		},
		"its end": func(w *world) {
			w.now = w.now.Add(30 * day)
			_ = w.svc.Release(bg, w.conv, true)
		},
		"purge": func(w *world) { _ = w.purgeReports() },
	} {
		for _, away := range []error{cliworker.ErrUnreachable, cliworker.ErrRemoving, cliworker.ErrClosed, cliworker.ErrPaused} {
			t.Run(name+": "+away.Error(), func(t *testing.T) {
				w, p := newPuttingWorld(t)
				w.away(p, away)
				force(w)
				w.away(p, nil)
				w.svc.Finish(bg, w.turn())
				w.savedEdit()
			})
		}
	}
}

func (w *world) seedOther() {
	first := w.conv
	w.conv = w.conversation(w.alice)
	w.seed(w.alice, w.team, "Team")
	w.exec(`UPDATE cli_file_copies SET last_used = ? WHERE conversation_id = ?`, ledgerTime(w.now.Add(time.Minute)), w.conv)
	w.conv = first
}

func TestAFailedSaveIsSeenAmongMoreChangesThanASummaryNames(t *testing.T) {
	w, f, sch := newSavesWorld(t)
	for i := range 201 {
		w.fw.edit(w.conv, fmt.Sprintf("notes/%d.md", i), "outside every space")
	}
	w.fw.edit(w.conv, "Team/a.md", "edited")
	f.fails = true
	w.dayPasses(sch, 8)
	w.keptEdit(true)
	w.dayPasses(sch, 7)
	f.fails = false
	if c := changeOf(t, w.prepare().Summary, "a.md"); c.Code != clifiles.CodeNotSaved {
		t.Fatalf("change = %+v", c)
	}
}

func TestAPurgeIsNotFooledByAWorkerThatCallsAFolderMissing(t *testing.T) {
	w, p := newPuttingWorld(t)
	p.put = func(int64, []string) error { return cliworker.ErrFilesMissing }
	if err := w.purgeReports(); err != nil {
		t.Fatal(err)
	}
	w.noReports()
	if len(w.fw.paths(w.conv)) != 0 {
		t.Fatalf("paths = %v", w.fw.paths(w.conv))
	}
	w.savedEdit()
}

func TestAPurgeThatBreaksOffDeletesNoDocument(t *testing.T) {
	w, p := newPuttingWorld(t)
	w.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, w.reports, w.alice)
	p.put = func(conversation int64, remove []string) error {
		if !slices.Equal(remove, []string{"Reports"}) {
			t.Errorf("removals = %v", remove)
		}
		w.fw.drop(conversation, "Reports/plan.md")
		return cliworker.ErrUnreachable
	}
	if err := w.purgeReports(); err == nil {
		t.Fatal("a purge that broke off reported success")
	}
	if p.last.CopyKey == "" || !p.last.CopyAdopt {
		t.Fatalf("the worker would refuse or set aside the folder: %+v", p.last)
	}
	p.put = nil
	w.svc.Finish(bg, w.turn())
	w.prepare()
	if _, ok := w.content(w.bob, w.reports, "plan.md"); !ok {
		t.Fatal("a document was deleted because a purge that broke off had removed its file")
	}
}

func TestASaveThatHangsLeavesTimeForTheRemoval(t *testing.T) {
	for name, run := range map[string]func(ctx context.Context, w *world) error{
		"purge": func(ctx context.Context, w *world) error {
			return w.svc.ReleaseSpace(ctx, w.reports, w.space(w.bob, w.reports).Generation)
		},
		"its end": func(ctx context.Context, w *world) error {
			w.now = w.now.Add(15 * day)
			return w.svc.Release(ctx, w.conv, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, p := newPuttingWorld(t)
			p.put = func(int64, []string) error { return cliworker.ErrFilesForeign }
			w.fw.collectLag = time.Minute
			ctx, cancel := context.WithTimeout(bg, 2*time.Second)
			defer cancel()
			if err := run(ctx, w); err != nil {
				t.Fatal(err)
			}
			if w.rowCount(w.conv) != 0 || len(w.fw.paths(w.conv)) != 0 {
				t.Fatalf("%d rows, %v", w.rowCount(w.conv), w.fw.paths(w.conv))
			}
		})
	}
}

func TestAConversationSharedMeanwhileDoesNotKeepItsFolderAtACleanup(t *testing.T) {
	w, f, sch := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.conv, w.bob)
	f.fails = true
	w.dayPasses(sch, 8)
	if w.rowCount(w.conv) != 0 || len(w.fw.paths(w.conv)) != 0 {
		t.Fatalf("%d rows, %v", w.rowCount(w.conv), w.fw.paths(w.conv))
	}
}

func TestAReleaseRefusedAsBusyDoesNotSayItsChangesWereLost(t *testing.T) {
	w, p := newPuttingWorld(t)
	w.fw.edit(w.conv, "Reports/plan.md", "edited in a space only read")
	p.remove = cliworker.ErrBusy
	if err := w.svc.Release(bg, w.conv, true); !errors.Is(err, cliworker.ErrBusy) {
		t.Fatalf("release = %v", err)
	}
	p.remove = nil
	if n := len(w.prepare().Summary.Changes); n != 1 {
		t.Fatalf("the refused change was named %d times", n)
	}
}

func TestAConversationThatMovesSaysWhatItsOldFolderLost(t *testing.T) {
	f := &failingSaves{}
	w := newNodeWorld(t, func(o *clifiles.Options) { f.Knowledge, o.Knowledge = o.Knowledge, f })
	w.put(w.world.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	f.fails = true
	p := w.svc.Prepare(bg, w.onNode())
	if c := changeOf(t, p.Summary, "a.md"); !p.Available || c.Code != clifiles.CodeNotSaved {
		t.Fatalf("prepared = %+v", p)
	}
}

func TestADocumentChangedMeanwhileIsNotSentOverAnEditWhoseSaveFailed(t *testing.T) {
	w, f, _ := newSavesWorld(t)
	w.put(w.alice, w.team, "gone.md", "gone")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "the agent's a")
	w.fw.edit(w.conv, "Team/new.md", "the agent's new")
	w.fw.edit(w.conv, "Team/gone.md", "the agent's gone")
	f.fails = true
	w.svc.Finish(bg, w.turn())
	w.put(w.alice, w.team, "a.md", "somebody's a")
	w.put(w.alice, w.team, "new.md", "somebody's new")
	w.put(w.alice, w.team, "other.md", "somebody's other")
	w.deleteDoc(w.alice, w.team, "gone.md")
	w.prepare()
	if got, _ := w.fw.read(w.conv, "Team/other.md"); got != "somebody's other" {
		t.Fatalf("a document with no unsaved edit was not sent: %q", got)
	}
	f.fails = false
	w.svc.Finish(bg, w.turn())
	for path, want := range map[string]string{
		"a.md": "somebody's a", "a (2).md": "the agent's a",
		"new.md": "somebody's new", "new (2).md": "the agent's new",
		"gone.md": "the agent's gone",
	} {
		if got, ok := w.content(w.alice, w.team, path); !ok || got != want {
			t.Errorf("%s = %q, %t; want %q", path, got, ok, want)
		}
	}
}
