package clifiles_test

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/schedule"
)

func (w *world) scheduler() *schedule.Service {
	w.t.Helper()
	return w.schedulerWith(schedule.Options{})
}

func (w *world) schedulerWith(opts schedule.Options) *schedule.Service {
	w.t.Helper()
	opts.Clock = func() time.Time { return w.now }
	sch := schedule.New(w.db, w.checker, opts)
	if err := w.svc.Attach(sch); err != nil {
		w.t.Fatal(err)
	}
	return sch
}

func (w *world) jobs() int {
	var n int
	if err := w.db.QueryRow(`SELECT count(*) FROM scheduled_jobs WHERE kind = ?`, string(clifiles.CleanupKind)).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestACleanupSavesAndRemovesAFolderIdleForSevenDaysAndLeavesAYoungerOne(t *testing.T) {
	w := newWorld(t, nil)
	sch := w.scheduler()
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	if w.jobs() != 1 {
		t.Fatalf("jobs = %d", w.jobs())
	}
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.now = w.now.Add(6 * 24 * time.Hour)
	sch.RunDue(bg)
	w.svc.Close()
	if w.rowCount(w.conv) == 0 || len(w.fw.paths(w.conv)) == 0 {
		t.Fatal("a folder idle for six days was removed")
	}
	w.now = w.now.Add(2 * 24 * time.Hour)
	sch.RunDue(bg)
	w.svc.Close()
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
	if w.rowCount(w.conv) != 0 || len(w.fw.paths(w.conv)) != 0 {
		t.Fatal("an idle folder was kept")
	}
	if w.jobs() != 0 {
		t.Fatal("the cleanup stayed scheduled after its folder was removed")
	}
}

func TestACleanupWhoseFolderIsGoneRemovesItself(t *testing.T) {
	w := newWorld(t, nil)
	sch := w.scheduler()
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.exec(`DELETE FROM cli_file_copies`)
	w.now = w.now.Add(25 * time.Hour)
	sch.RunDue(bg)
	if w.jobs() != 0 {
		t.Fatal("the cleanup stayed scheduled")
	}
}

func TestReleaseAsyncSavesThenRemovesAndCloseWaits(t *testing.T) {
	w := newWorld(t, nil)
	w.scheduler()
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.svc.ReleaseAsync(w.conv)
	w.svc.Close()
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
	if w.rowCount(w.conv) != 0 || w.jobs() != 0 {
		t.Fatal("the folder or its cleanup was kept")
	}
}

func TestDeletingAConversationDropsItsCopiesAndManifests(t *testing.T) {
	w := newWorld(t, nil)
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	var manifests int
	if err := w.db.QueryRow(`SELECT count(*) FROM cli_file_manifest`).Scan(&manifests); err != nil || manifests == 0 {
		t.Fatalf("manifests = %d, %v", manifests, err)
	}
	w.exec(`DELETE FROM conversations WHERE id = ?`, w.conv)
	if err := w.db.QueryRow(`SELECT count(*) FROM cli_file_manifest`).Scan(&manifests); err != nil {
		t.Fatal(err)
	}
	if w.rowCount(w.conv) != 0 || manifests != 0 {
		t.Fatalf("copies = %d, manifests = %d", w.rowCount(w.conv), manifests)
	}
}

func TestACleanupThatTakesLongerThanTheSchedulersTimeLimitStillSavesAndRemovesTheFolder(t *testing.T) {
	w := newWorld(t, nil)
	sch := w.schedulerWith(schedule.Options{Lease: time.Second, Timeout: 100 * time.Millisecond})
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, "Team/a.md", "edited")
	w.fw.collectLag = 300 * time.Millisecond
	w.now = w.now.Add(8 * 24 * time.Hour)
	sch.RunDue(bg)
	w.svc.Close()
	if got, _ := w.content(w.alice, w.team, "a.md"); got != "edited" {
		t.Fatalf("a.md = %q", got)
	}
	if w.rowCount(w.conv) != 0 || len(w.fw.paths(w.conv)) != 0 || w.jobs() != 0 {
		t.Fatalf("the folder was kept: rows %d jobs %d", w.rowCount(w.conv), w.jobs())
	}
}
