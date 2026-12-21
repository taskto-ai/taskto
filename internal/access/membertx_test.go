package access

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func (w *world) memberTx(userID, spaceID int64) (Space, error) {
	w.e.t.Helper()
	ctx := context.Background()
	tx, err := w.e.db.BeginTx(ctx, nil)
	if err != nil {
		w.e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	return w.e.c.CheckMemberTx(ctx, tx, userID, spaceID)
}

func (w *world) checkTx(userID, spaceID int64) (Space, error) {
	w.e.t.Helper()
	ctx := context.Background()
	tx, err := w.e.db.BeginTx(ctx, nil)
	if err != nil {
		w.e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	return w.e.c.CheckTx(ctx, tx, userID, spaceID)
}

func (w *world) disable(u *user) {
	w.e.t.Helper()
	if _, err := w.e.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339), u.id); err != nil {
		w.e.t.Fatal(err)
	}
}

func TestCheckMemberTxIsTheMembersAccessWhetherOrNotTheyAreDisabled(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		user  *user
		space Space
		want  Role
	}{
		"a shared space as an editor":   {w.alice, w.shared, RoleEditor},
		"a shared space as a viewer":    {w.bob, w.shared, RoleViewer},
		"their own private space":       {w.alice, w.alicePrivate, RoleOwner},
		"the owner's own private space": {w.owner, w.ownerPrivate, RoleOwner},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := w.memberTx(c.user.id, c.space.ID)
			if err != nil || s.Role != c.want || s.ID != c.space.ID {
				t.Fatalf("CheckMemberTx = %+v, %v, want role %q", s, err, c.want)
			}
		})
	}
	w.disable(w.alice)
	if s, err := w.memberTx(w.alice.id, w.shared.ID); err != nil || s.Role != RoleEditor {
		t.Fatalf("a disabled member's CheckMemberTx = %+v, %v, want their membership still found", s, err)
	}
	if _, err := w.checkTx(w.alice.id, w.shared.ID); !errors.Is(err, ErrDisabled) {
		t.Fatalf("CheckTx for a disabled member = %v, want ErrDisabled", err)
	}
}

func TestCheckMemberTxFindsNothingOutsideTheMembersAccess(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		user  *user
		space Space
	}{
		"a shared space they are not in":            {w.mallory, w.shared},
		"another member's private space":            {w.mallory, w.alicePrivate},
		"a space of a workspace they are not in":    {w.alice, w.otherShared},
		"another workspace's private space":         {w.alice, w.otherPrivate},
		"a space that does not exist":               {w.alice, Space{ID: 1 << 40}},
		"a former member's shared space":            {w.gone, w.shared},
		"a former member's own private space":       {w.gone, w.gonePrivate},
		"a space of the workspace they left behind": {w.stranger, w.shared},
	} {
		t.Run(name, func(t *testing.T) {
			if s, err := w.memberTx(c.user.id, c.space.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("CheckMemberTx = %+v, %v, want ErrNotFound", s, err)
			}
		})
	}
}

func TestCheckMemberTxDoesNotTakeAMembershipOfAnotherWorkspaceForTheSpacesOwn(t *testing.T) {
	w := newWorld(t)
	var owner int64
	if err := w.e.db.QueryRow(`SELECT owner_id FROM spaces WHERE id = ?`, w.gonePrivate.ID).Scan(&owner); err != nil || owner != w.gone.id {
		t.Fatalf("the fixture's private space has owner %d, %v, want the former member %d", owner, err, w.gone.id)
	}
	if _, err := w.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.other, w.gone.id); err != nil {
		t.Fatal(err)
	}
	w.disable(w.gone)
	if s, err := w.memberTx(w.gone.id, w.gonePrivate.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CheckMemberTx = %+v, %v: a membership of another workspace gave access to the space they left", s, err)
	}
	var seen sql.NullInt64
	if err := w.e.db.QueryRow(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.gone.id).Scan(&seen); err != nil || seen.Int64 != 0 {
		t.Fatalf("the former member still belongs to the workspace: %v, %v", seen, err)
	}
}

func TestDisabledOnATransactionReadsTheTransactionsOwnWrites(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	tx, err := w.e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if off, err := w.e.c.On(tx).Disabled(ctx, w.alice.id); err != nil || off {
		t.Fatalf("Disabled before = %v, %v, want false", off, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339), w.alice.id); err != nil {
		t.Fatal(err)
	}
	if off, err := w.e.c.On(tx).Disabled(ctx, w.alice.id); err != nil || !off {
		t.Fatalf("Disabled inside the transaction that disabled the account = %v, %v, want true", off, err)
	}
}

func TestCheckMemberTxOfASuspendedWorkspaceIsSuspendedForItsMembersAndNotFoundForOutsiders(t *testing.T) {
	w := newWorld(t)
	if _, err := w.memberTx(w.stranger.id, w.otherShared.ID); err != nil {
		t.Fatalf("before the request: %v", err)
	}
	if _, err := w.e.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.other); err != nil {
		t.Fatal(err)
	}
	if _, err := w.memberTx(w.stranger.id, w.otherShared.ID); !errors.Is(err, ErrSuspended) {
		t.Fatalf("a member of a suspended workspace: %v, want ErrSuspended", err)
	}
	if _, err := w.memberTx(w.alice.id, w.otherShared.ID); !errors.Is(err, ErrNotFound) || errors.Is(err, ErrSuspended) {
		t.Fatalf("an outsider: %v, want a plain ErrNotFound", err)
	}
	if _, err := w.memberTx(w.alice.id, w.shared.ID); err != nil {
		t.Fatalf("another workspace: %v", err)
	}
}
