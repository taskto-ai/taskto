package legalholds

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type world struct {
	t       *testing.T
	db      *sql.DB
	svc     *Service
	now     time.Time
	ws      int64
	other   int64
	ann     int64
	bob     int64
	team    int64
	teamGen int64
	private int64
	foreign int64
}

func ptr[T any](v T) *T { return &v }

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, now: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	w.svc = New(d).WithClock(func() time.Time { return w.now })
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	for _, ws := range []int64{w.ws, w.other} {
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, ws, w.ann)
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws, w.bob)
	}
	w.team = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, w.ws)
	w.teamGen = w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.team)
	w.private = w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, w.ws, w.bob)
	w.foreign = w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Elsewhere') RETURNING id`, w.other)
	return w
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) tryPlace(ws, actor int64, in Input) (Hold, error) {
	w.t.Helper()
	return inTx(w, func(tx *sql.Tx) (Hold, error) { return w.svc.PlaceTx(context.Background(), tx, ws, actor, in) })
}

func (w *world) place(ws, actor int64, in Input) Hold {
	w.t.Helper()
	h, err := w.tryPlace(ws, actor, in)
	if err != nil {
		w.t.Fatal(err)
	}
	return h
}

func (w *world) tryRelease(ws, actor, id int64) (Hold, error) {
	w.t.Helper()
	return inTx(w, func(tx *sql.Tx) (Hold, error) { return w.svc.ReleaseTx(context.Background(), tx, ws, actor, id) })
}

func inTx(w *world, f func(tx *sql.Tx) (Hold, error)) (Hold, error) {
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	h, err := f(tx)
	if err != nil {
		_ = tx.Rollback()
		return Hold{}, err
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return h, nil
}

func (w *world) holds() int64 { return w.scalar(`SELECT count(*) FROM legal_holds`) }
func (w *world) audited() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'legal_hold_%'`)
}

func wantCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestAnAdminPlacesAHoldOnASharedSpaceAndItIsAudited(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen, Label: "  Case 12  "})
	if h.Kind != KindSpace || *h.SpaceID != w.team || *h.SpaceGeneration != w.teamGen || h.Label != "Case 12" ||
		h.PlacedBy == nil || h.PlacedBy.Name != "Ann" || h.PlacedAt != "2026-12-20T09:00:00.000Z" || h.ReleasedAt != nil {
		t.Fatalf("hold = %+v", h)
	}
	var details, target string
	var targetCreated sql.NullString
	if err := w.db.QueryRow(`SELECT details, target_type, target_created_at FROM audit_events WHERE action = 'legal_hold_placed'`).Scan(&details, &target, &targetCreated); err != nil {
		t.Fatal(err)
	}
	if details != `{"kind":"space"}` || target != "legal_hold" || targetCreated.String != h.PlacedAt {
		t.Fatalf("audit = %s %s %v", details, target, targetCreated)
	}
	if strings.Contains(details, "Case") {
		t.Fatal("the label is in the audit event")
	}
	second := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	if second.ID == h.ID {
		t.Fatal("a second hold on the same space is its own row")
	}
}

func TestAnAuditRangeHoldKeepsItsBounds(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z"), To: ptr("2026-06-30T23:59:59.999Z")})
	if *h.From != "2026-01-01T00:00:00.000Z" || *h.To != "2026-06-30T23:59:59.999Z" || h.SpaceID != nil {
		t.Fatalf("hold = %+v", h)
	}
	open := w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	if open.To != nil {
		t.Fatalf("open range = %+v", open)
	}
}

func TestARefusedPlacementRecordsNothing(t *testing.T) {
	w := newWorld(t)
	gen := w.teamGen
	wrong := gen + 1
	zero := int64(0)
	cases := map[string]struct {
		ws, actor int64
		in        Input
		code      apierr.Code
	}{
		"a member":                   {w.ws, w.bob, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &gen}, apierr.CodeAdminOnly},
		"someone outside":            {w.ws + 100, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &gen}, apierr.CodeAdminOnly},
		"a generation that changed":  {w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &wrong}, apierr.CodeLegalHoldSpaceChanged},
		"another workspace's space":  {w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.foreign, SpaceGeneration: &gen}, apierr.CodeLegalHoldSpaceNotFound},
		"a private space":            {w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.private, SpaceGeneration: &gen}, apierr.CodeLegalHoldSpaceNotFound},
		"no such space":              {w.ws, w.ann, Input{Kind: KindSpace, SpaceID: ptr(w.team + 999), SpaceGeneration: &gen}, apierr.CodeLegalHoldSpaceNotFound},
		"a zero generation":          {w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &zero}, apierr.CodeLegalHoldKind},
		"no kind":                    {w.ws, w.ann, Input{SpaceID: &w.team, SpaceGeneration: &gen}, apierr.CodeLegalHoldKind},
		"a space with a range":       {w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &gen, From: ptr("2026-01-01T00:00:00.000Z")}, apierr.CodeLegalHoldKind},
		"a range with a space":       {w.ws, w.ann, Input{Kind: KindAuditRange, SpaceID: &w.team, From: ptr("2026-01-01T00:00:00.000Z")}, apierr.CodeLegalHoldKind},
		"a range with no start":      {w.ws, w.ann, Input{Kind: KindAuditRange}, apierr.CodeLegalHoldKind},
		"a start that isn't a stamp": {w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01")}, apierr.CodeLegalHoldRange},
		"an end before the start":    {w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-02-01T00:00:00.000Z"), To: ptr("2026-01-01T00:00:00.000Z")}, apierr.CodeLegalHoldRange},
		"a long label":               {w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z"), Label: strings.Repeat("x", MaxLabel+1)}, apierr.CodeLegalHoldLabel},
		"a label with a line break":  {w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z"), Label: "a\nb"}, apierr.CodeLegalHoldLabel},
	}
	for name, c := range cases {
		_, err := w.tryPlace(c.ws, c.actor, c.in)
		if err == nil {
			t.Errorf("%s: placed", name)
			continue
		}
		var api *apierr.Error
		if !errors.As(err, &api) || api.Code != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	if w.holds() != 0 || w.audited() != 0 {
		t.Fatalf("refused requests left %d holds and %d audit rows", w.holds(), w.audited())
	}
}

func TestASpaceThatGotAnIdBackInheritsNoHold(t *testing.T) {
	w := newWorld(t)
	w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	w.exec(`DELETE FROM spaces WHERE id = ?`, w.team)
	w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team again')`, w.team, w.ws)
	if w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.team) == w.teamGen {
		t.Fatal("the new space has the old generation")
	}
	_, err := w.tryPlace(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	wantCode(t, err, apierr.CodeLegalHoldSpaceChanged)
	if got := w.scalar(`SELECT count(*) FROM legal_holds h JOIN spaces s ON s.id = h.space_id AND s.generation = h.space_generation WHERE h.released_at IS NULL`); got != 0 {
		t.Fatalf("the new space is covered by %d holds", got)
	}
	if w.holds() != 1 {
		t.Fatal("the ledger lost the hold of the removed space")
	}
}

func TestReleasingKeepsTheLedgerRow(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen, Label: "Case 12"})
	w.now = w.now.Add(48 * time.Hour)
	released, err := w.tryRelease(w.ws, w.ann, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if released.ReleasedAt == nil || *released.ReleasedAt != "2026-12-22T09:00:00.000Z" || released.ReleasedBy == nil || released.ReleasedBy.Name != "Ann" ||
		released.PlacedAt != h.PlacedAt || released.Label != "Case 12" || released.PlacedBy == nil {
		t.Fatalf("released = %+v", released)
	}
	all, err := w.svc.List(context.Background(), w.ws, "")
	if err != nil || len(all.Holds) != 1 || all.Holds[0].ReleasedAt == nil {
		t.Fatalf("the ledger = %+v, %v", all, err)
	}
	inForce, err := w.svc.List(context.Background(), w.ws, StateInForce)
	if err != nil || len(inForce.Holds) != 0 {
		t.Fatalf("in force = %+v, %v", inForce, err)
	}
	_, err = w.tryRelease(w.ws, w.ann, h.ID)
	wantCode(t, err, apierr.CodeLegalHoldReleased)
	if w.audited() != 2 {
		t.Fatalf("%d audit rows, want a placement and a release", w.audited())
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'legal_hold_released'`).Scan(&details); err != nil || details != `{"kind":"space"}` {
		t.Fatalf("release audit = %s, %v", details, err)
	}
}

func TestAReleaseRefusedRecordsNothingAndChangesNothing(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	before := w.audited()
	_, err := w.tryRelease(w.ws, w.bob, h.ID)
	wantCode(t, err, apierr.CodeAdminOnly)
	_, err = w.tryRelease(w.other, w.ann, h.ID)
	wantCode(t, err, apierr.CodeLegalHoldNotFound)
	_, err = w.tryRelease(w.ws, w.ann, h.ID+99)
	wantCode(t, err, apierr.CodeLegalHoldNotFound)
	if w.audited() != before || w.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 {
		t.Fatal("a refused release changed something")
	}
}

func TestTheLedgerCannotBeDeletedOrRewritten(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	if _, err := w.db.Exec(`DELETE FROM legal_holds WHERE id = ?`, h.ID); err == nil {
		t.Fatal("a hold was deleted")
	}
	if _, err := w.db.Exec(`UPDATE legal_holds SET label = 'other' WHERE id = ?`, h.ID); err == nil {
		t.Fatal("a hold was rewritten")
	}
	if _, err := w.tryRelease(w.ws, w.ann, h.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`UPDATE legal_holds SET released_at = NULL WHERE id = ?`, h.ID); err == nil {
		t.Fatal("a release was undone")
	}
}

func TestAWorkspaceKeepsAtMostTwoHundredHoldsInForce(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < MaxInForce; i++ {
		w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	}
	_, err := w.tryPlace(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	wantCode(t, err, apierr.CodeLegalHoldLimit)
	if _, err := w.db.Exec(`INSERT INTO legal_holds (workspace_id, kind, range_from) VALUES (?, 'audit_range', '2026-01-01T00:00:00.000Z')`, w.ws); err == nil {
		t.Fatal("the table took a 201st hold")
	}
	w.place(w.other, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	first := w.scalar(`SELECT min(id) FROM legal_holds WHERE workspace_id = ?`, w.ws)
	if _, err := w.tryRelease(w.ws, w.ann, first); err != nil {
		t.Fatal(err)
	}
	w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
}

func TestDeletingAWorkspaceRemovesItsLedger(t *testing.T) {
	w := newWorld(t)
	w.place(w.other, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.other)
	if w.scalar(`SELECT count(*) FROM legal_holds WHERE workspace_id = ?`, w.other) != 0 {
		t.Fatal("a removed workspace left holds behind")
	}
}
