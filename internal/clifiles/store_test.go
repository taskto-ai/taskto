package clifiles_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/clifiles"
)

type headFails struct {
	clifiles.Knowledge
	space int64
}

func (h *headFails) Head(ctx context.Context, sp access.Space) (string, error) {
	if sp.ID == h.space {
		return "", errors.New("the space can't be read")
	}
	return h.Knowledge.Head(ctx, sp)
}

func newWorldWithHeads(t *testing.T) (*world, *headFails) {
	t.Helper()
	heads := &headFails{}
	w := newWorld(t, func(o *clifiles.Options) {
		heads.Knowledge = o.Knowledge
		o.Knowledge = heads
	})
	w.put(w.bob, w.reports, "secret.md", "secret")
	w.put(w.alice, w.team, "a.md", "a")
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Reports/secret.md", "Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
	return w, heads
}

func TestTheFoldersOfAFirstTurnAreRecordedInOneTransaction(t *testing.T) {
	begins := func(spaces int) int64 {
		w := newWorld(t, nil)
		for i := range spaces {
			id := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, w.ws, fmt.Sprintf("Extra %d", i))
			w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, id, w.alice)
		}
		var n atomic.Int64
		var count func()
		count = func() { n.Add(1); w.hooks.BeforeBegin(count) }
		w.hooks.BeforeBegin(count)
		p := w.prepare()
		counted := n.Load()
		if !p.Available {
			t.Fatalf("prepared = %+v", p)
		}
		var readable int
		w.scan(&readable, `SELECT count(*) FROM space_members WHERE user_id = ?`, w.alice)
		if rows := w.rowCount(w.conv); rows != readable+1 {
			t.Fatalf("%d folder rows for %d shared spaces and the private one", rows, readable)
		}
		return counted
	}
	if one, many := begins(1), begins(8); one != many {
		t.Fatalf("%d transactions with eight more spaces, %d with one", many, one)
	}
}

func TestAFirstTurnThatCannotRecordEveryFolderRecordsNone(t *testing.T) {
	w := newWorld(t, nil)
	id := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Extra') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, id, w.alice)
	w.exec(`CREATE TRIGGER refuse_second_folder BEFORE INSERT ON cli_file_copies
		WHEN EXISTS (SELECT 1 FROM cli_file_copies WHERE conversation_id = NEW.conversation_id)
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if p := w.prepare(); p.Available {
		t.Fatal("the turn got a working folder although a space's row was refused")
	}
	if n := w.rowCount(w.conv); n != 0 {
		t.Fatalf("%d folder rows were left behind by a refused start", n)
	}
	w.exec(`DROP TRIGGER refuse_second_folder`)
	if p := w.prepare(); !p.Available {
		t.Fatalf("the next turn got no working folder: %+v", p)
	}
	if n := w.rowCount(w.conv); n < 2 {
		t.Fatalf("%d folder rows after a start that worked", n)
	}
}

func TestARetryThatFailsKeepsTheRowsOfTheFolderOnTheWorker(t *testing.T) {
	w, heads := newWorldWithHeads(t)
	before := w.rowCount(w.conv)
	w.exec(`UPDATE cli_file_copies SET ready = 0`)
	heads.space = w.team
	if p := w.prepare(); p.Available {
		t.Fatal("the turn got a working folder although a space couldn't be read")
	}
	if n := w.rowCount(w.conv); n != before {
		t.Fatalf("%d folder rows after a retry that failed, %d before it", n, before)
	}
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		t.Fatal(err)
	}
	if got := w.fw.paths(w.conv); len(got) != 0 {
		t.Fatalf("files left on the worker after the release: %v", got)
	}
	if n := w.rowCount(w.conv); n != 0 {
		t.Fatalf("%d folder rows after the release", n)
	}
}

func TestASpaceTheOwnerLeftIsRemovedByTheNextTurnThatWorks(t *testing.T) {
	w, heads := newWorldWithHeads(t)
	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.reports, w.alice)
	heads.space = w.team
	if p := w.prepare(); p.Available {
		t.Fatal("the turn got a working folder although a space couldn't be read")
	}
	heads.space = 0
	if p := w.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := w.fw.paths(w.conv); !slices.Equal(got, []string{"Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
}
