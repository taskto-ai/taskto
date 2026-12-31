package clifiles_test

import (
	"testing"

	"taskto.ai/taskto/internal/clifiles"
)

func TestAPurgeWithNoWorkerDropsOnlyTheCopyOfThePurgedSpace(t *testing.T) {
	w, _, _ := newSavesWorld(t)
	w.fw.edit(w.conv, "Team/a.md", "edited")
	before := w.rowCount(w.conv)
	withWorker := w.svc
	opts := w.opts
	opts.Worker, opts.Nodes = nil, &fakeNodes{nodes: map[int64]*nodeEntry{}}
	w.svc = clifiles.New(opts)
	if err := w.svc.Release(bg, w.conv, false); err == nil || w.rowCount(w.conv) != before {
		t.Fatalf("outside a purge a folder nobody could remove was forgotten: %v, %d rows", err, w.rowCount(w.conv))
	}
	if err := w.purgeReports(); err != nil {
		t.Fatalf("a worker that isn't there holds the purge: %v", err)
	}
	if w.rowCount(w.conv) != before-1 || w.scalar(`SELECT count(*) FROM cli_file_copies WHERE space_id = ?`, w.reports) != 0 {
		t.Fatalf("%d copies are left", w.rowCount(w.conv))
	}
	w.svc = withWorker
	w.svc.Finish(bg, w.turn())
	w.savedEdit()
}

func TestAPurgeWaitsForAComputerThatIsOffWhenThereIsNoWorker(t *testing.T) {
	w := newNodeWorld(t, func(o *clifiles.Options) { o.Worker = nil })
	w.put(w.world.alice, w.team, "a.md", "one")
	w.svc.Prepare(bg, w.onNode())
	w.nodes.set(aliceNode, clifiles.ErrNodeOffline)
	if err := w.svc.ReleaseSpace(bg, w.team, w.space(w.world.alice, w.team).Generation); err == nil || w.rowCount(w.conv) == 0 {
		t.Fatalf("the copy on a paired computer was dropped with the worker's: %v", err)
	}
}
