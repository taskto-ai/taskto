package adoption

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type settingsWorld struct {
	t      *testing.T
	db     *sql.DB
	svc    *Service
	ws     int64
	other  int64
	ann    int64
	bob    int64
	exiled int64
	rival  int64
}

func newSettingsWorld(t *testing.T) *settingsWorld {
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
	w := &settingsWorld{t: t, db: d, svc: New(d)}
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.exiled = w.scalar(`INSERT INTO users (email, name, password_hash, disabled_at) VALUES ('eve@example.com', 'Eve', 'x', '2026-01-01T00:00:00.000Z') RETURNING id`)
	w.rival = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('rae@example.com', 'Rae', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.exiled)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.rival)
	return w
}

func (w *settingsWorld) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *settingsWorld) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *settingsWorld) audits() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'adoption_settings_changed'`)
}

func (w *settingsWorld) rows() int64 {
	return w.scalar(`SELECT count(*) FROM adoption_settings`)
}

func ptr(n int64) *int64 { return &n }

func input(size int64, minutes *int64, version int64) SettingsInput {
	return SettingsInput{MinGroupSize: ptr(size), MinutesPerTurn: minutes, Version: ptr(version)}
}

func TestAWorkspaceWithNoRowReadsTheDefaultsAndAReadWritesNothing(t *testing.T) {
	w := newSettingsWorld(t)
	got, err := w.svc.Settings(context.Background(), w.ws)
	if err != nil {
		t.Fatal(err)
	}
	if got.MinGroupSize != 5 || got.MinutesPerTurn != nil || got.Version != 0 {
		t.Fatalf("defaults = %+v", got)
	}
	if w.rows() != 0 || w.audits() != 0 {
		t.Fatalf("a read left %d rows and %d audit events", w.rows(), w.audits())
	}
}

func TestSavingChangesTheSettingsOnceAndAuditsWithoutTheMinutes(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	saved, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(8, ptr(37), 0))
	if err != nil {
		t.Fatal(err)
	}
	if saved.MinGroupSize != 8 || saved.MinutesPerTurn == nil || *saved.MinutesPerTurn != 37 || saved.Version != 1 {
		t.Fatalf("saved = %+v", saved)
	}
	again, err := w.svc.Settings(ctx, w.ws)
	if err != nil || again.MinGroupSize != 8 || *again.MinutesPerTurn != 37 || again.Version != 1 {
		t.Fatalf("read back = %+v, %v", again, err)
	}
	cleared, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(8, nil, 1))
	if err != nil || cleared.MinutesPerTurn != nil || cleared.Version != 2 {
		t.Fatalf("cleared = %+v, %v", cleared, err)
	}
	if w.audits() != 2 {
		t.Fatalf("%d audit events, want one per change", w.audits())
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'adoption_settings_changed' ORDER BY id LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"min_group_size":8,"minutes_per_turn_set":true}` {
		t.Fatalf("details = %s", details)
	}
}

func TestAValueBelowTheFloorOrOutOfRangeIsRefusedAndRecordsNothing(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	bad := []SettingsInput{
		input(2, nil, 0), input(0, nil, 0), input(-5, nil, 0), input(1001, nil, 0),
		input(5, ptr(0), 0), input(5, ptr(241), 0), input(5, ptr(-1), 0),
		{MinutesPerTurn: ptr(5), Version: ptr(0)}, {MinGroupSize: ptr(5)}, input(5, nil, -1),
	}
	for i, in := range bad {
		if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d: err = %v", i, err)
		}
	}
	if w.rows() != 0 || w.audits() != 0 {
		t.Fatalf("refused values left %d rows and %d audit events", w.rows(), w.audits())
	}
	for _, edge := range []SettingsInput{input(3, ptr(1), 0), input(1000, ptr(240), 1)} {
		if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, edge); err != nil {
			t.Errorf("edge %+v: %v", edge, err)
		}
	}
}

func TestAStaleVersionIsRefusedWithTheCurrentSettings(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(6, nil, 0)); err != nil {
		t.Fatal(err)
	}
	before := w.audits()
	_, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(9, ptr(10), 0))
	var changed *ChangedError
	if !errors.As(err, &changed) || changed.Current.MinGroupSize != 6 || changed.Current.Version != 1 {
		t.Fatalf("err = %v", err)
	}
	if got, _ := w.svc.Settings(ctx, w.ws); got.MinGroupSize != 6 || w.audits() != before {
		t.Fatalf("a stale save changed %+v or recorded an event", got)
	}
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(6, nil, 5)); !errors.As(err, &changed) {
		t.Fatalf("a future version = %v", err)
	}
}

func TestASaveThatChangesNothingKeepsTheVersionAndRecordsNothing(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	same, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(5, nil, 0))
	if err != nil || same.Version != 0 || w.rows() != 0 || w.audits() != 0 {
		t.Fatalf("a default saved again = %+v, %v, %d rows, %d events", same, err, w.rows(), w.audits())
	}
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(7, ptr(4), 0)); err != nil {
		t.Fatal(err)
	}
	before := w.audits()
	same, err = w.svc.SetSettings(ctx, w.ws, w.ann, input(7, ptr(4), 1))
	if err != nil || same.Version != 1 || w.audits() != before {
		t.Fatalf("unchanged save = %+v, %v, %d events", same, err, w.audits())
	}
}

func TestOnlyAnEnabledAdminOfTheWorkspaceChangesItsSettings(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	stranger := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('sam@example.com', 'Sam', 'x') RETURNING id`)
	for name, actor := range map[string]int64{"a member": w.bob, "a disabled admin": w.exiled, "a stranger": stranger} {
		if _, err := w.svc.SetSettings(ctx, w.ws, actor, input(9, nil, 0)); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := w.svc.SetSettings(ctx, w.ws, w.rival, input(9, nil, 0)); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("the admin of another workspace only: err = %v", err)
	}
	if _, err := w.svc.SetSettings(ctx, w.other, w.bob, input(9, nil, 0)); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("a member of another workspace: err = %v", err)
	}
	if w.rows() != 0 || w.audits() != 0 {
		t.Fatalf("a refused change left %d rows and %d events", w.rows(), w.audits())
	}
}

func TestSettingsAreOfOneWorkspaceAndGoWithIt(t *testing.T) {
	w := newSettingsWorld(t)
	ctx := context.Background()
	if _, err := w.svc.SetSettings(ctx, w.ws, w.ann, input(12, ptr(3), 0)); err != nil {
		t.Fatal(err)
	}
	if other, _ := w.svc.Settings(ctx, w.other); other.MinGroupSize != 5 || other.Version != 0 {
		t.Fatalf("another workspace reads %+v", other)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if w.rows() != 0 {
		t.Fatalf("%d rows outlived their workspace", w.rows())
	}
}

func TestTheTableRefusesAGroupSizeBelowTheFloorWhateverTheCode(t *testing.T) {
	w := newSettingsWorld(t)
	for _, size := range []int64{0, 2, 1001} {
		if _, err := w.db.Exec(`INSERT INTO adoption_settings (workspace_id, min_group_size) VALUES (?, ?)`, w.ws, size); err == nil {
			t.Errorf("a group size of %d was stored", size)
		}
	}
	for _, minutes := range []int64{0, 241} {
		if _, err := w.db.Exec(`INSERT INTO adoption_settings (workspace_id, minutes_per_turn) VALUES (?, ?)`, w.ws, minutes); err == nil {
			t.Errorf("%d minutes per turn were stored", minutes)
		}
	}
	if MinGroupFloor != 3 {
		t.Fatalf("the floor is %d", MinGroupFloor)
	}
}
