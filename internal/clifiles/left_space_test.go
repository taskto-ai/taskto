package clifiles_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
)

type stuckWorker struct {
	clifiles.Worker
	stuck bool
}

func (s *stuckWorker) FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error) {
	if s.stuck {
		return false, errors.New("the worker can't be reached")
	}
	return s.Worker.FilesRemove(ctx, a, conversation)
}

type leftSpace struct {
	*world
	worker *stuckWorker
}

func newLeftSpace(t *testing.T) *leftSpace {
	t.Helper()
	l := &leftSpace{worker: &stuckWorker{}}
	l.world = newWorld(t, func(o *clifiles.Options) { l.worker.Worker, o.Worker = o.Worker, l.worker })
	l.put(l.bob, l.reports, "secret.md", "secret")
	l.put(l.alice, l.team, "a.md", "a")
	if p := l.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	l.leave()
	return l
}

func (l *leftSpace) leave() {
	l.t.Helper()
	l.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, l.reports, l.alice)
}

func (l *leftSpace) turnThatFails() {
	l.t.Helper()
	l.worker.stuck, l.fw.putErr = true, errors.New("the worker can't be reached")
	if p := l.prepare(); p.Available {
		l.t.Fatal("the turn got a working folder from a worker that can't be reached")
	}
	l.worker.stuck, l.fw.putErr = false, nil
}

func (l *leftSpace) rowsOf(space int64) int {
	l.t.Helper()
	var n int
	l.scan(&n, `SELECT count(*) FROM cli_file_copies WHERE conversation_id = ? AND space_id = ?`, l.conv, space)
	return n
}

func TestALeftSpaceIsRemovedAfterSendsAndCleanupsThatFailed(t *testing.T) {
	l := newLeftSpace(t)
	for range 2 {
		l.turnThatFails()
		if l.rowsOf(l.reports) != 1 {
			t.Fatal("the row of a folder that is still on the worker is gone")
		}
	}
	if p := l.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := l.fw.paths(l.conv); !slices.Equal(got, []string{"Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
	if l.rowsOf(l.reports) != 0 {
		t.Fatal("the row of a removed folder was kept")
	}
}

func TestTheNameOfALeftSpacesFolderIsNotGivenAwayWhileItIsOnTheWorker(t *testing.T) {
	l := newLeftSpace(t)
	other := l.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'reports') RETURNING id`, l.ws)
	l.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, other, l.alice)
	l.put(l.alice, other, "new.md", "new")
	l.turnThatFails()
	if l.rowsOf(l.reports) != 1 || l.rowsOf(other) != 1 {
		t.Fatalf("%d rows of the left space, %d of the new one", l.rowsOf(l.reports), l.rowsOf(other))
	}
	if p := l.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := l.fw.paths(l.conv); !slices.Equal(got, []string{"Team/a.md", "reports (2)/new.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestAReleaseFindsTheFolderOfALeftSpaceAfterASendThatFailed(t *testing.T) {
	for name, release := range map[string]func(l *leftSpace) error{
		"conversation": func(l *leftSpace) error { return l.svc.Release(bg, l.conv, true) },
		"space": func(l *leftSpace) error {
			var generation int64
			l.scan(&generation, `SELECT generation FROM spaces WHERE id = ?`, l.reports)
			return l.svc.ReleaseSpace(bg, l.reports, generation)
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLeftSpace(t)
			l.turnThatFails()
			if err := release(l); err != nil {
				t.Fatal(err)
			}
			if got := l.fw.paths(l.conv); len(got) != 0 {
				t.Fatalf("paths = %v", got)
			}
			if n := l.rowCount(l.conv); n != 0 {
				t.Fatalf("%d rows", n)
			}
		})
	}
}

func TestASpaceJoinedAgainAfterASendThatFailedLosesNoDocument(t *testing.T) {
	l := newLeftSpace(t)
	l.turnThatFails()
	l.fw.drop(l.conv, "Reports/secret.md")
	l.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, l.reports, l.alice)
	if p := l.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if _, ok := l.content(l.bob, l.reports, "secret.md"); !ok {
		t.Fatal("a document was deleted because a send that failed had removed its file")
	}
	if got := l.fw.paths(l.conv); !slices.Equal(got, []string{"Reports/secret.md", "Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
}

func TestAFolderSentAgainKeepsItsNameWhenItsSpaceWasRenamed(t *testing.T) {
	l := newLeftSpace(t)
	l.exec(`UPDATE cli_file_copies SET ready = 0`)
	l.exec(`UPDATE spaces SET name = 'Crew' WHERE id = ?`, l.team)
	l.turnThatFails()
	if p := l.prepare(); !p.Available {
		t.Fatalf("prepared = %+v", p)
	}
	if got := l.fw.paths(l.conv); !slices.Equal(got, []string{"Team/a.md"}) {
		t.Fatalf("paths = %v", got)
	}
}
