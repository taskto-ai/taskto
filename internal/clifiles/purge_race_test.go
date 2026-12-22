package clifiles_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/spacedeletion"
)

type headHook struct {
	clifiles.Knowledge
	before func(sp access.Space)
}

func (h *headHook) Head(ctx context.Context, sp access.Space) (string, error) {
	if h.before != nil {
		h.before(sp)
	}
	return h.Knowledge.Head(ctx, sp)
}

type releaseThenWait struct {
	svc      *clifiles.Service
	released chan struct{}
	resume   chan struct{}
}

func (r *releaseThenWait) ReleaseSpace(ctx context.Context, space, generation int64) error {
	err := r.svc.ReleaseSpace(ctx, space, generation)
	close(r.released)
	<-r.resume
	return err
}

type purgeRace struct {
	*world
	hook    *headHook
	folders *releaseThenWait
	purger  *spacedeletion.Purger
	dataDir string
}

func newPurgeRace(t *testing.T) *purgeRace {
	t.Helper()
	r := &purgeRace{hook: &headHook{}, dataDir: t.TempDir()}
	r.world = newWorld(t, func(o *clifiles.Options) { r.hook.Knowledge, o.Knowledge = o.Knowledge, r.hook })
	r.put(r.bob, r.reports, "secret.md", "secret")
	r.put(r.alice, r.team, "a.md", "a")
	r.folders = &releaseThenWait{svc: r.svc, released: make(chan struct{}), resume: make(chan struct{})}
	r.purger = spacedeletion.NewPurger(spacedeletion.PurgeOptions{
		DB: r.db, DataDir: r.dataDir, Knowledge: r.kb, WorkingFolders: r.folders, Clock: func() time.Time { return r.now },
	})
	return r
}

func ledgerTime(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }

func (w *world) requestSpaceDeletion(space int64) int64 {
	w.t.Helper()
	id := w.insert(`INSERT INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_by, requested_at, purge_after)
		SELECT workspace_id, id, generation, 0, ?, ?, ? FROM spaces WHERE id = ? RETURNING id`,
		w.alice, ledgerTime(w.now.Add(-48*time.Hour)), ledgerTime(w.now.Add(-time.Hour)), space)
	w.exec(`UPDATE spaces SET archived_at = ? WHERE id = ?`, ledgerTime(w.now.Add(-48*time.Hour)), space)
	return id
}

func (r *purgeRace) duringTheTurn(waitFor <-chan struct{}, purge func() error) clifiles.Prepared {
	r.t.Helper()
	ended := make(chan error, 1)
	started := false
	r.hook.before = func(sp access.Space) {
		if sp.ID != r.team || started {
			return
		}
		started = true
		go func() { ended <- purge() }()
		select {
		case <-waitFor:
		case err := <-ended:
			ended <- err
		}
	}
	p := r.prepare()
	if waitFor != nil {
		close(r.folders.resume)
	}
	if err := <-ended; err != nil {
		r.t.Fatal(err)
	}
	if !started {
		r.t.Fatal("the purge never ran")
	}
	return p
}

func (r *purgeRace) noFileOf(folder string) {
	r.t.Helper()
	for _, p := range r.fw.paths(r.conv) {
		if strings.HasPrefix(p, folder+"/") {
			r.t.Fatalf("files of the purged space are on the worker: %v", r.fw.paths(r.conv))
		}
	}
}

func (r *purgeRace) backedUp() {
	r.t.Helper()
	status, err := json.Marshal(backup.Status{LastAttempt: r.now.Add(-time.Hour), LastSuccess: r.now.Add(-time.Hour), At: "02:00"})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(backup.StatusPath(r.dataDir)), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(backup.StatusPath(r.dataDir), status, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func TestASpacePurgedWhileATurnReadsItsSpacesLeavesNoFileOnTheWorker(t *testing.T) {
	for _, whole := range []bool{false, true} {
		t.Run(fmt.Sprintf("ended before the rows are written: %t", whole), func(t *testing.T) {
			r := newPurgeRace(t)
			r.backedUp()
			waitFor := (<-chan struct{})(r.folders.released)
			if whole {
				waitFor = nil
				close(r.folders.resume)
			}
			id := r.requestSpaceDeletion(r.reports)
			p := r.duringTheTurn(waitFor, func() error {
				out, err := r.purger.Purge(bg, id)
				if err == nil && out != spacedeletion.OutcomePurged {
					t.Errorf("the purge's outcome = %d", out)
				}
				return err
			})
			r.noFileOf("Reports")
			if got := r.fw.paths(r.conv); !p.Available || !slices.Equal(got, []string{"Team/a.md"}) {
				t.Fatalf("the turn lost the space that stays: %+v, %v", p, got)
			}
		})
	}
}

func TestAPurgeThatWaitedForATurnKeepsTheFolderTheTurnCleaned(t *testing.T) {
	r := newPurgeRace(t)
	if p := r.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	id := r.requestSpaceDeletion(r.reports)
	r.exec(`UPDATE space_deletions SET state = 'purging', purge_started_at = ? WHERE id = ?`, ledgerTime(r.now), id)
	var generation int64
	r.scan(&generation, `SELECT generation FROM spaces WHERE id = ?`, r.reports)
	ended := make(chan error, 1)
	r.hook.before = func(sp access.Space) {
		if sp.ID == r.team {
			go func() { ended <- r.svc.ReleaseSpace(bg, r.reports, generation) }()
			time.Sleep(100 * time.Millisecond)
		}
	}
	p := r.prepare()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if got := r.fw.paths(r.conv); !p.Available || !slices.Equal(got, []string{"Team/a.md"}) {
		t.Fatalf("the running turn lost its folder: %+v, %v", p, got)
	}
}

func TestAWorkspacePurgedWhileATurnReadsItsSpacesLeavesNoFileOnTheWorker(t *testing.T) {
	r := newPurgeRace(t)
	r.exec(`UPDATE workspaces SET is_setup = 0 WHERE id = ?`, r.ws)
	sp := r.space(r.alice, r.reports)
	r.duringTheTurn(r.folders.released, func() error {
		id := r.insert(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
			SELECT id, created_at, ?, ? FROM workspaces WHERE id = ? RETURNING id`,
			ledgerTime(r.now.Add(-48*time.Hour)), ledgerTime(r.now.Add(-time.Hour)), r.ws)
		r.exec(`UPDATE workspace_deletions SET state = 'purging', purge_started_at = ? WHERE id = ?`, ledgerTime(r.now), id)
		done, err := r.purger.Remove(bg, sp, func(context.Context, *sql.Tx) error { return nil }, time.Now().Add(time.Minute))
		if err == nil && !done {
			t.Error("the space was not removed")
		}
		return err
	})
	r.noFileOf("Reports")
}

func TestASpaceBeingPurgedIsLeftOutAndTheOthersAreSent(t *testing.T) {
	r := newPurgeRace(t)
	if p := r.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	id := r.requestSpaceDeletion(r.reports)
	if r.prepare(); len(r.fw.paths(r.conv)) != 2 {
		t.Fatalf("a deletion that is only requested changed the folder: %v", r.fw.paths(r.conv))
	}
	r.exec(`UPDATE space_deletions SET state = 'purging', purge_started_at = ? WHERE id = ?`, ledgerTime(r.now), id)
	if p := r.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := r.fw.paths(r.conv); !slices.Equal(got, []string{"Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
}
