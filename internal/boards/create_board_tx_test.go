package boards

import (
	"context"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func (w *world) boardCount() int {
	w.e.t.Helper()
	var n int
	if err := w.e.db.QueryRow(`SELECT count(*) FROM boards`).Scan(&n); err != nil {
		w.e.t.Fatal(err)
	}
	return n
}

func (w *world) createBoardTx(user int64, space int64, name string, commit bool) (Board, error) {
	w.e.t.Helper()
	tx, err := w.e.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.e.t.Fatal(err)
	}
	b, err := w.e.s.CreateBoardTx(context.Background(), tx, Actor{UserID: user}, space, name)
	if err != nil || !commit {
		_ = tx.Rollback()
		return b, err
	}
	if err := tx.Commit(); err != nil {
		w.e.t.Fatal(err)
	}
	return b, nil
}

func TestCreateBoardTxRolledBackLeavesNoBoard(t *testing.T) {
	w := newWorld(t)
	before := w.boardCount()
	b, err := w.createBoardTx(w.alice.id, w.shared.ID, "Roadmap", false)
	if err != nil || b.ID == 0 {
		t.Fatalf("board = %+v, error = %v", b, err)
	}
	if n := w.boardCount(); n != before {
		t.Fatalf("%d boards after a rollback, %d before", n, before)
	}
}

func TestCreateBoardTxCommittedMakesTheTrimmedTeamBoard(t *testing.T) {
	w := newWorld(t)
	before := w.boardCount()
	b, err := w.createBoardTx(w.alice.id, w.shared.ID, "  Roadmap  ", true)
	if err != nil {
		t.Fatal(err)
	}
	if n := w.boardCount(); n != before+1 {
		t.Fatalf("%d boards, want %d", n, before+1)
	}
	var name, kind string
	var createdBy int64
	if err := w.e.db.QueryRow(`SELECT name, kind, created_by FROM boards WHERE id = ?`, b.ID).Scan(&name, &kind, &createdBy); err != nil {
		t.Fatal(err)
	}
	if name != "Roadmap" || kind != "team" || createdBy != w.alice.id {
		t.Errorf("board = %q %q by %d", name, kind, createdBy)
	}
}

func TestCreateBoardTxRefusesWhoMayNotWrite(t *testing.T) {
	w := newWorld(t)
	before := w.boardCount()
	cases := map[string]struct {
		user  int64
		space int64
		want  error
	}{
		"a viewer":            {w.bob.id, w.shared.ID, ErrReadOnly},
		"an archived space":   {w.alice.id, w.archived.ID, errSpaceArchived},
		"a member outside":    {w.mallory.id, w.shared.ID, ErrNotFound},
		"another workspace's": {w.alice.id, w.otherShared.ID, ErrNotFound},
		"a private space":     {w.alice.id, w.alicePrivate.ID, ErrInvalid},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := w.createBoardTx(c.user, c.space, "Roadmap", true); !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want %v", err, c.want)
			}
		})
	}
	if n := w.boardCount(); n != before {
		t.Fatalf("%d boards after refusals, %d before", n, before)
	}
}

func TestCreateBoardTxChecksTheNameRule(t *testing.T) {
	w := newWorld(t)
	before := w.boardCount()
	for name, input := range map[string]string{"empty": "", "blank": "  ", "too long": strings.Repeat("a", maxNameLen+1)} {
		t.Run(name, func(t *testing.T) {
			_, err := w.createBoardTx(w.alice.id, w.shared.ID, input, true)
			var bad *invalidError
			if !errors.As(err, &bad) || bad.code != apierr.CodeBoardNameLength {
				t.Fatalf("error = %v, want %s", err, apierr.CodeBoardNameLength)
			}
		})
	}
	if n := w.boardCount(); n != before {
		t.Fatalf("%d boards after refused names, %d before", n, before)
	}
}
