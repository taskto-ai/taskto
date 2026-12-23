package clifiles_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/knowledge"
)

var errBroken = errors.New("the worker stopped answering")

type breakingWorker struct {
	clifiles.Worker
	disk         *fakeWorker
	sendBreaks   bool
	removeBreaks bool
	removesFirst string
}

func (b *breakingWorker) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, r io.Reader) (cliworker.PutResult, error) {
	if !b.sendBreaks {
		return b.Worker.FilesPut(ctx, a, conversation, lim, remove, r)
	}
	for _, gone := range remove {
		b.lose(conversation, gone)
	}
	_, _ = io.Copy(io.Discard, r)
	return cliworker.PutResult{}, errBroken
}

func (b *breakingWorker) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	if !b.removeBreaks {
		return b.Worker.FilesRemove(ctx, a, conversation)
	}
	if b.removesFirst != "" {
		b.lose(conversation, b.removesFirst)
	}
	return false, errBroken
}

func (b *breakingWorker) lose(conversation int64, name string) {
	for _, p := range b.disk.paths(conversation) {
		if p == name || strings.HasPrefix(p, name+"/") {
			b.disk.drop(conversation, p)
		}
	}
}

func newBreakingWorld(t *testing.T, budget int) (*world, *breakingWorker) {
	t.Helper()
	b := &breakingWorker{}
	w := newWorld(t, func(o *clifiles.Options) {
		b.Worker, o.Worker = o.Worker, b
		o.RemovalBudget = budget
	})
	b.disk = w.fw
	for _, name := range []string{"a.md", "b.md", "old.md"} {
		w.put(w.alice, w.team, name, name)
	}
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	return w, b
}

func (w *world) deleteDoc(user, space int64, name string) {
	w.t.Helper()
	sp := w.space(user, space)
	sp.Access = access.Write
	doc, err := w.kb.Read(bg, sp, name, "")
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.kb.Delete(bg, sp, name, doc.Version, editor, ""); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) keepsDocs(names ...string) {
	w.t.Helper()
	for _, name := range names {
		if _, ok := w.content(w.alice, w.team, name); !ok {
			w.t.Errorf("%s was deleted, and no agent deleted it", name)
		}
	}
}

func (w *world) keepsLarge(name, want string) {
	w.t.Helper()
	_, rc, err := w.kb.Stream(bg, w.space(w.alice, w.team), name, "")
	if err != nil {
		w.t.Fatalf("%s was deleted, and nobody deleted it: %v", name, err)
	}
	defer rc.Close()
	if body, err := io.ReadAll(rc); err != nil || string(body) != want {
		w.t.Fatalf("%d bytes of %s, %v", len(body), name, err)
	}
}

func (w *world) nextTurnHas(paths ...string) {
	w.t.Helper()
	p := w.prepare()
	if !p.Available || len(p.Summary.Changes) != 0 {
		w.t.Errorf("prepared = %+v", p)
	}
	if got := w.fw.paths(w.conv); !slices.Equal(got, paths) {
		w.t.Errorf("paths = %v", got)
	}
	if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 0 {
		w.t.Errorf("changes = %+v", sum.Changes)
	}
}

func TestASendAndACleanupThatBreakOffDeleteNoDocument(t *testing.T) {
	w, b := newBreakingWorld(t, 1)
	w.deleteDoc(w.alice, w.team, "old.md")
	b.sendBreaks, b.removeBreaks = true, true
	if p := w.prepare(); p.Available {
		t.Fatal("the turn got a folder whose send broke off")
	}
	if got := w.fw.paths(w.conv); len(got) != 0 {
		t.Fatalf("the send removed nothing before it broke off: %v", got)
	}
	b.sendBreaks, b.removeBreaks = false, false
	w.nextTurnHas("Team/a.md", "Team/b.md")
	w.keepsDocs("a.md", "b.md")
}

func TestACleanupThatRemovesPartOfAFolderDeletesNoDocument(t *testing.T) {
	w, b := newBreakingWorld(t, 0)
	w.fw.putErr = errBroken
	b.removeBreaks, b.removesFirst = true, "Team/a.md"
	if p := w.prepare(); p.Available {
		t.Fatal("the turn got a folder whose send broke off")
	}
	w.fw.putErr, b.removeBreaks = nil, false
	w.nextTurnHas("Team/a.md", "Team/b.md", "Team/old.md")
	w.keepsDocs("a.md", "b.md", "old.md")
}

func TestAReleaseThatRemovesPartOfAFolderDeletesNoDocument(t *testing.T) {
	for name, release := range map[string]func(w *world) error{
		"archive": func(w *world) error { return w.svc.Release(bg, w.conv, true) },
		"purge of another space": func(w *world) error {
			return w.svc.ReleaseSpace(bg, w.reports, w.space(w.bob, w.reports).Generation)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, b := newBreakingWorld(t, 0)
			b.sendBreaks, b.removeBreaks, b.removesFirst = true, true, "Team/a.md"
			if err := release(w); err == nil {
				t.Fatal("the release of a folder that is still there succeeded")
			}
			if sum := w.svc.Finish(bg, w.turn()); len(sum.Changes) != 0 {
				t.Errorf("changes = %+v", sum.Changes)
			}
			b.sendBreaks, b.removeBreaks = false, false
			w.nextTurnHas("Team/a.md", "Team/b.md", "Team/old.md")
			w.keepsDocs("a.md", "b.md", "old.md")
		})
	}
}

func TestAnUploadThatBreaksOffDeletesNoLargeFile(t *testing.T) {
	b := &breakingWorker{}
	w := newNodeWorld(t, func(o *clifiles.Options) {
		o.UploadAbove, o.UploadPause, o.RemovalBudget = 50, -1, 1
	})
	up := newUploadingWorker(w.alice)
	b.Worker, b.disk = up, w.alice
	w.nodes.nodes[aliceNode].worker = struct {
		clifiles.Worker
		clifiles.Uploader
	}{b, up}
	big := bigBody(300, "z")
	w.put(w.world.alice, w.team, "film.zip", big)
	w.put(w.world.alice, w.team, "old.md", "old")
	turn := w.turn()
	turn.Node = aliceNode
	if p := w.svc.Prepare(bg, turn); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	w.deleteDoc(w.world.alice, w.team, "old.md")
	up.fault = func(string, int) (int, error) { return 0, errBroken }
	b.removeBreaks = true
	if p := w.svc.Prepare(bg, turn); p.Available {
		t.Fatal("the turn got a folder whose upload broke off")
	}
	up.fault, b.removeBreaks = nil, false
	if p := w.svc.Prepare(bg, turn); !p.Available || len(p.Summary.Changes) != 0 {
		t.Errorf("prepared = %+v", p)
	}
	w.keepsLarge("film.zip", big)
}

func TestTheAgentsEditsAreSavedBeforeASendThatBreaksOff(t *testing.T) {
	w, b := newBreakingWorld(t, 1)
	w.fw.edit(w.conv, "Team/a.md", "edited by the agent")
	w.fw.drop(w.conv, "Team/b.md")
	w.deleteDoc(w.alice, w.team, "old.md")
	b.sendBreaks, b.removeBreaks = true, true
	w.prepare()
	b.sendBreaks, b.removeBreaks = false, false
	w.nextTurnHas("Team/a.md")
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited by the agent" {
		t.Fatalf("a.md = %q", got)
	}
	if _, ok := w.content(w.alice, w.team, "b.md"); ok {
		t.Fatal("the agent's own deletion was lost")
	}
}

func TestARefusedDeletionIsNotMadeLaterAndTheFileComesBack(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.bob, w.reports, "plan.md", "plan")
	w.prepare()
	w.fw.drop(w.conv, "Reports/plan.md")
	if c := changeOf(t, w.svc.Finish(bg, w.turn()), "plan.md"); c.Code != clifiles.CodeReadOnly {
		t.Fatalf("change = %+v", c)
	}
	w.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, w.reports, w.alice)
	w.nextTurnHas("Reports/plan.md")
	if _, ok := w.content(w.bob, w.reports, "plan.md"); !ok {
		t.Fatal("a deletion that was refused was made later")
	}
}

func TestAPurgeCheckThatFailsKeepsTheAgentsUnsavedEdits(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited by the agent")
	w.exec(`ALTER TABLE space_deletions RENAME TO space_deletions_away`)
	if p := w.prepare(); p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("prepared = %+v", p)
	}
	w.exec(`ALTER TABLE space_deletions_away RENAME TO space_deletions`)
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited by the agent" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestATurnOnAFolderThatIsThereTakesThreeWriteTransactions(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	var n atomic.Int64
	var count func()
	count = func() { n.Add(1); w.hooks.BeforeBegin(count) }
	w.hooks.BeforeBegin(count)
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if n.Load() != 3 {
		t.Fatalf("%d transactions: one saves, one writes the rows, one records the send", n.Load())
	}
}

func TestADeletionRefusedUnderALegalHoldIsNotMadeWhenTheHoldEnds(t *testing.T) {
	w := newWorld(t, nil)
	held := true
	w.kb.SetLegalHold(func(access.Space) (bool, error) { return held, nil })
	big := bigBody(300, "z")
	w.put(w.alice, w.team, "film.zip", big)
	w.prepare()
	w.fw.drop(w.conv, "Team/film.zip")
	if c := changeOf(t, w.svc.Finish(bg, w.turn()), "film.zip"); c.Outcome != "refused" {
		t.Fatalf("change = %+v", c)
	}
	held = false
	w.nextTurnHas("Team/film.zip")
	w.keepsLarge("film.zip", big)
}

func TestAReleaseThatCannotReachTheComputerKeepsTheAgentsUnsavedEdits(t *testing.T) {
	w := newNodeWorld(t)
	w.put(w.world.alice, w.team, "a.md", "a")
	w.svc.Prepare(bg, w.onNode())
	w.alice.edit(w.conv, "Team/a.md", "edited while the computer was off")
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	if err := w.svc.ReleaseSpace(bg, w.reports, w.space(w.world.bob, w.reports).Generation); err == nil {
		t.Fatal("a folder on a computer that is off was released")
	}
	w.nodes.set(aliceNode, nil)
	if p := w.svc.Prepare(bg, w.onNode()); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got, _ := w.content(w.world.alice, w.team, "a.md"); got != "edited while the computer was off" {
		t.Fatalf("a.md = %q", got)
	}
}

func TestAFolderThatVanishesBetweenTheCollectAndTheSendIsSentInFull(t *testing.T) {
	b := &vanishingWorker{}
	w := newWorld(t, func(o *clifiles.Options) { b.Worker, o.Worker = o.Worker, b })
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.team, "b.md", "b")
	w.prepare()
	w.fw.edit(w.conv, "Team/b.md", "edited by the agent")
	b.vanish = func() { delete(w.fw.disk, w.conv) }
	p := w.prepare()
	if !p.Available || changeOf(t, p.Summary, "b.md").Outcome != "saved" {
		t.Fatalf("prepared = %+v", p)
	}
	w.nextTurnHas("Team/a.md", "Team/b.md")
	w.keepsDocs("a.md", "b.md")
}

type vanishingWorker struct {
	clifiles.Worker
	vanish func()
}

func (v *vanishingWorker) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, r io.Reader) (cliworker.PutResult, error) {
	if v.vanish != nil {
		v.vanish()
		v.vanish = nil
	}
	return v.Worker.FilesPut(ctx, a, conversation, lim, remove, r)
}

func TestAReleaseRefusedBecauseATurnRunsKeepsThatTurnsEdits(t *testing.T) {
	for name, release := range map[string]func(w *world, ctx context.Context) error{
		"idle": func(w *world, ctx context.Context) error { return w.svc.Release(ctx, w.conv, false) },
		"purge of a space": func(w *world, ctx context.Context) error {
			return w.svc.ReleaseSpace(ctx, w.reports, w.space(w.bob, w.reports).Generation)
		},
	} {
		t.Run(name, func(t *testing.T) {
			busy := &busyWorker{}
			w := newWorld(t, func(o *clifiles.Options) { busy.Worker, o.Worker = o.Worker, busy })
			w.put(w.alice, w.team, "a.md", "a")
			w.prepare()
			w.fw.edit(w.conv, "Team/a.md", "edited while the release asked")
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			busy.asked = cancel
			if err := release(w, ctx); !errors.Is(err, cliworker.ErrBusy) {
				t.Fatalf("release = %v", err)
			}
			if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != "" {
				t.Fatalf("summary = %+v", sum)
			}
			if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited while the release asked" {
				t.Fatalf("a.md = %q", got)
			}
			if n := w.scalar(`SELECT count(*) FROM cli_file_copies WHERE ready = 0`); n != 0 {
				t.Fatalf("%d rows are not trusted, and nothing was removed", n)
			}
		})
	}
}

type busyWorker struct {
	clifiles.Worker
	asked func()
}

func (b *busyWorker) FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, r io.Reader) (cliworker.PutResult, error) {
	if b.asked == nil {
		return b.Worker.FilesPut(ctx, a, conversation, lim, remove, r)
	}
	b.asked()
	return cliworker.PutResult{}, cliworker.ErrBusy
}

func (b *busyWorker) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	if b.asked == nil {
		return b.Worker.FilesRemove(ctx, a, conversation)
	}
	b.asked()
	return false, cliworker.ErrBusy
}

func TestADeletionSavedInATurnThatIsCancelledIsNotMadeAgain(t *testing.T) {
	w := newWorld(t, nil)
	mine := w.private(w.alice)
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, mine, "a.md", "a")
	w.prepare()
	w.fw.drop(w.conv, "Team/a.md")
	w.fw.drop(w.conv, "My files/a.md")
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	w.kb.OnCommit(func(access.Space, []knowledge.Change) { cancel() })
	w.svc.Finish(ctx, w.turn())
	saved, other := w.team, mine
	if _, there := w.content(w.alice, w.team, "a.md"); there {
		saved, other = mine, w.team
	}
	if _, there := w.content(w.alice, saved, "a.md"); there {
		t.Fatal("the turn was cancelled before it saved a deletion")
	}
	if _, there := w.content(w.alice, other, "a.md"); !there {
		t.Fatal("the turn was cancelled after it saved both deletions")
	}
	w.put(w.alice, saved, "a.md", "a")
	w.prepare()
	if _, there := w.content(w.alice, saved, "a.md"); !there {
		t.Fatal("a document the person brought back was deleted again")
	}
	if _, there := w.content(w.alice, other, "a.md"); there {
		t.Fatal("the agent's other deletion was lost")
	}
}

func TestAFolderDamagedBeforeTheUpgradeDeletesNoDocument(t *testing.T) {
	const migration = "0373_cli_folders_sent_again.sql"
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.put(w.alice, w.team, "b.md", "b")
	w.prepare()
	w.fw.drop(w.conv, "Team/a.md")
	if n := w.scalar(`SELECT count(*) FROM cli_file_copies c JOIN cli_file_manifest m ON m.copy_id = c.id WHERE c.ready = 1 AND m.path = 'a.md'`); n != 1 {
		t.Fatalf("%d ready rows list the file the folder lacks", n)
	}
	w.exec(`DELETE FROM schema_migrations WHERE name = ?`, migration)
	if ran, err := db.Migrate(bg, w.db); err != nil || !slices.Equal(ran, []string{migration}) {
		t.Fatalf("migrated %v, %v", ran, err)
	}
	w.nextTurnHas("Team/a.md", "Team/b.md")
	w.keepsDocs("a.md", "b.md")
	if last := w.fw.putRemoves[len(w.fw.putRemoves)-1]; !slices.Contains(last, "Team") {
		t.Fatalf("the damaged folder was not replaced: %v", last)
	}
}

func TestAFolderThatVanishesWhileAFirstTurnUploadsDeletesNoDocument(t *testing.T) {
	w, up := uploadWorld(t)
	w.put(w.world.alice, w.team, "a.md", "a")
	w.put(w.world.alice, w.team, "film.zip", bigBody(300, "z"))
	up.fault = func(op string, _ int) (int, error) {
		if op == "finish" {
			w.alice.mu.Lock()
			delete(w.alice.disk, w.conv)
			w.alice.mu.Unlock()
		}
		return 0, nil
	}
	if p := w.svc.Prepare(bg, w.onNode()); p.Available {
		t.Fatal("the turn got a folder that lost its files while it was sent")
	}
	up.fault = nil
	if sum := w.svc.Finish(bg, w.onNode()); len(sum.Changes) != 0 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
	if p := w.svc.Prepare(bg, w.onNode()); !p.Available || len(p.Summary.Changes) != 0 {
		t.Fatalf("prepared = %+v", p)
	}
	w.keepsDocs("a.md")
}

func TestATurnWhoseFolderWasReleasedWhileItRanSaysItsFilesWereNotSaved(t *testing.T) {
	for name, breaks := range map[string]bool{"released": false, "release that broke off": true} {
		t.Run(name, func(t *testing.T) {
			w, b := newBreakingWorld(t, 0)
			w.fw.edit(w.conv, "Team/a.md", "edited while the purge ran")
			b.removeBreaks = breaks
			if err := w.svc.Release(bg, w.conv, false); (err != nil) != breaks {
				t.Fatalf("release = %v", err)
			}
			if sum := w.svc.Finish(bg, w.turn()); sum.Unavailable != clifiles.ReasonFailed {
				t.Fatalf("the edits were lost and the summary is %+v", sum)
			}
		})
	}
}

func TestATurnThatNeverGotAFolderIsNotToldItLostOne(t *testing.T) {
	w, b := newBreakingWorld(t, 1)
	w.deleteDoc(w.alice, w.team, "old.md")
	b.sendBreaks, b.removeBreaks = true, true
	w.prepare()
	if sum := w.svc.Finish(bg, w.turn()); !sum.Empty() {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestAFailedSendStillNamesWhatTheSaveBeforeItRefused(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.bob, w.reports, "plan.md", "plan")
	w.prepare()
	w.fw.edit(w.conv, "Reports/plan.md", "edited in a space only read")
	w.fw.putErr = errBroken
	p := w.prepare()
	if p.Available || p.Summary.Unavailable != clifiles.ReasonFailed {
		t.Fatalf("prepared = %+v", p)
	}
	if c := changeOf(t, p.Summary, "plan.md"); c.Code != clifiles.CodeReadOnly {
		t.Fatalf("change = %+v", c)
	}
}
