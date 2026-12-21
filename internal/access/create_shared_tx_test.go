package access

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) sharedRows(workspace int64) [3]int {
	return [3]int{
		e.count(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, workspace),
		e.count(`SELECT count(*) FROM space_members m JOIN spaces s ON s.id = m.space_id WHERE s.workspace_id = ? AND s.kind = 'shared'`, workspace),
		e.count(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND action = 'space_created'`, workspace),
	}
}

func TestCreateSharedTxRolledBackLeavesNothing(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	before := e.sharedRows(ws)
	tx, err := e.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.c.CreateSharedTx(context.Background(), tx, ws, owner.id, "Launch"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if after := e.sharedRows(ws); after != before {
		t.Fatalf("rows (spaces, members, events) = %v after a rollback, %v before", after, before)
	}
}

func TestCreateSharedTxCommittedMakesTheSpaceItsEditorAndOneEvent(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	before := e.sharedRows(ws)
	tx, err := e.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	id, generation, err := e.c.CreateSharedTx(context.Background(), tx, ws, owner.id, "  Launch  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	after := e.sharedRows(ws)
	for i := range after {
		if after[i]-before[i] != 1 {
			t.Errorf("row kind %d grew by %d, want 1", i, after[i]-before[i])
		}
	}
	var name, role string
	var gen int64
	if err := e.db.QueryRow(`SELECT s.name, s.generation, m.role FROM spaces s JOIN space_members m ON m.space_id = s.id AND m.user_id = ? WHERE s.id = ?`,
		owner.id, id).Scan(&name, &gen, &role); err != nil {
		t.Fatal(err)
	}
	if name != "Launch" || gen != generation || role != string(RoleEditor) {
		t.Errorf("space = %q generation %d role %q, want \"Launch\" generation %d editor", name, gen, role, generation)
	}
}

func TestCreateSharedTxChecksTheNameRuleLikeTheRoute(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	before := e.sharedRows(ws)
	for name, input := range map[string]string{"empty": "", "blank": " \t ", "too long": strings.Repeat("a", maxNameLen+1)} {
		t.Run(name, func(t *testing.T) {
			tx, err := e.db.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			_, _, err = e.c.CreateSharedTx(context.Background(), tx, ws, owner.id, input)
			var ae *apierr.Error
			if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest || ae.Code != apierr.CodeSpaceNameLength || ae.Params["max"] != maxNameLen {
				t.Fatalf("error = %v, want 400 %s with max %d", err, apierr.CodeSpaceNameLength, maxNameLen)
			}
		})
	}
	if after := e.sharedRows(ws); after != before {
		t.Fatalf("rows = %v after refused names, %v before", after, before)
	}
	tx, err := e.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, _, err := e.c.CreateSharedTx(context.Background(), tx, ws, owner.id, strings.Repeat("é", maxNameLen)); err != nil {
		t.Fatalf("a name of %d characters is refused: %v", maxNameLen, err)
	}
}
