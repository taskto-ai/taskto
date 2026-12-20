package spaceretention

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
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
)

type world struct {
	t       *testing.T
	db      *sql.DB
	svc     *Service
	now     time.Time
	server  time.Duration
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
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, now: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), server: 90 * day}
	policy := func(context.Context, retention.Querier) (retention.Decision, error) {
		return retention.Decision{Keep: w.server}, nil
	}
	w.svc = New(d, key, policy).WithClock(func() time.Time { return w.now })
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

func (w *world) deleted(space, generation int64, name string, ago time.Duration) {
	w.t.Helper()
	var collection int64
	err := w.db.QueryRow(`SELECT id FROM record_collections WHERE space_id = ? AND name = ?`, space, name).Scan(&collection)
	if errors.Is(err, sql.ErrNoRows) {
		collection = w.scalar(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration) VALUES (?, ?, ?, 1, '{}') RETURNING id`, space, generation, name)
	} else if err != nil {
		w.t.Fatal(err)
	}
	w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, ?)`, collection, retention.Stamp(w.now.Add(-ago)))
}

func (w *world) set(actor int64, space int64, in Change) (Window, error) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := w.svc.SetTx(context.Background(), tx, w.ws, actor, space, in)
	if err != nil {
		_ = tx.Rollback()
		return Window{}, err
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return out, nil
}

func (w *world) preview(actor, space, generation, days int64) Preview {
	w.t.Helper()
	p, err := w.svc.Preview(context.Background(), w.ws, actor, space, generation, days)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) rows() int64 { return w.scalar(`SELECT count(*) FROM space_retention`) }
func (w *world) audited() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'space_retention_changed'`)
}

func (w *world) shorten(days int64) Window {
	w.t.Helper()
	current, err := w.svc.Get(context.Background(), w.ws, w.ann, w.team)
	if err != nil {
		w.t.Fatal(err)
	}
	p := w.preview(w.ann, w.team, w.teamGen, days)
	out, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr(days), Version: current.Version, Receipt: &p.Receipt})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func wantCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func TestAShorterWindowNeedsTheReceiptOfItsPreviewAndIsAudited(t *testing.T) {
	w := newWorld(t)
	w.deleted(w.team, w.teamGen, "records", 40*day)
	w.deleted(w.team, w.teamGen, "notes", 10*day)

	_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30)})
	wantCode(t, err, apierr.CodeSpaceRetentionConfirmationRequired)
	var api *apierr.Error
	errors.As(err, &api)
	if api.Params["count"] != int64(1) {
		t.Fatalf("params = %v", api.Params)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("a refused change left %d rows and %d audit rows", w.rows(), w.audited())
	}

	p := w.preview(w.ann, w.team, w.teamGen, 30)
	if p.KeepDays != 30 || p.Receipt.Count != 1 || p.Receipt.Receipt == "" {
		t.Fatalf("preview = %+v", p)
	}
	out, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: &p.Receipt})
	if err != nil {
		t.Fatal(err)
	}
	if out.KeepDays == nil || *out.KeepDays != 30 || out.Version != 1 || *out.ServerKeepDays != 90 || *out.EffectiveKeepDays != 30 || out.UpdatedBy == nil || out.UpdatedBy.Name != "Ann" {
		t.Fatalf("window = %+v", out)
	}
	if w.audited() != 1 {
		t.Fatalf("%d audit rows, want 1", w.audited())
	}
	var details, target string
	if err := w.db.QueryRow(`SELECT details, target_type FROM audit_events WHERE action = 'space_retention_changed'`).Scan(&details, &target); err != nil {
		t.Fatal(err)
	}
	if target != "space" || strings.Contains(details, "Team") || !strings.Contains(details, `"keep_days":30`) {
		t.Fatalf("audit row = %s %s", target, details)
	}
	setting, ok, err := Lookup(context.Background(), w.db, w.team, w.teamGen)
	if err != nil || !ok || setting.KeepDays != 30 || !setting.UpdatedAt.Equal(w.now) {
		t.Fatalf("lookup = %+v %v %v", setting, ok, err)
	}
}

func TestAReceiptIsBoundToTheAdminTheSpaceTheDaysAndTheCount(t *testing.T) {
	w := newWorld(t)
	w.deleted(w.team, w.teamGen, "records", 40*day)
	other := w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Other') RETURNING id`, w.ws)
	otherGen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, other)
	w.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)

	good := w.preview(w.ann, w.team, w.teamGen, 30)
	forged := Receipt{Count: good.Receipt.Count, Receipt: strings.Repeat("0", len(good.Receipt.Receipt))}
	bobs := w.preview(w.bob, w.team, w.teamGen, 30)
	elsewhere := w.preview(w.ann, other, otherGen, 30)
	otherDays := w.preview(w.ann, w.team, w.teamGen, 31)
	lowered := Receipt{Count: 0, Receipt: good.Receipt.Receipt}
	for name, r := range map[string]*Receipt{
		"none": nil, "forged": &forged, "another admin's": &bobs.Receipt, "another space's": &elsewhere.Receipt,
		"another number of days": &otherDays.Receipt, "a count lowered by hand": &lowered, "not hex": {Count: 1, Receipt: "zz"},
	} {
		_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: r})
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		wantCode(t, err, apierr.CodeSpaceRetentionConfirmationRequired)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused changes left %d rows and %d audit rows", w.rows(), w.audited())
	}

	w.deleted(w.team, w.teamGen, "records", 50*day)
	_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: &good.Receipt})
	wantCode(t, err, apierr.CodeSpaceRetentionConfirmationRequired)
	if w.rows() != 0 {
		t.Fatal("a preview that no longer holds was accepted")
	}
	fresh := w.preview(w.ann, w.team, w.teamGen, 30)
	if fresh.Receipt.Count != 2 {
		t.Fatalf("count = %d", fresh.Receipt.Count)
	}
	if _, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: &fresh.Receipt}); err != nil {
		t.Fatal(err)
	}
}

func TestThePreviewCountsEveryDeletedRecordOfTheSpaceOlderThanTheWindowAndNoOthers(t *testing.T) {
	w := newWorld(t)
	w.deleted(w.team, w.teamGen, "records", 40*day)
	w.deleted(w.team, w.teamGen, "records", 29*day)
	w.deleted(w.team, w.teamGen, "notes", 31*day)
	w.deleted(w.foreign, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.foreign), "records", 400*day)
	w.exec(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration) VALUES (?, ?, 'live', 1, '{}')`, w.team, w.teamGen)
	w.exec(`INSERT INTO records (collection_id, data, declared) SELECT id, '{}', 1 FROM record_collections WHERE name = 'live' AND space_id = ?`, w.team)
	if got := w.preview(w.ann, w.team, w.teamGen, 30).Receipt.Count; got != 2 {
		t.Fatalf("count = %d, want the 40 and 31 day old records", got)
	}

	app := w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'Expenses', '{}') RETURNING id`, w.team)
	collection := w.scalar(`INSERT INTO record_collections (space_id, space_generation, app_id, name, version, declaration) VALUES (?, ?, ?, 'receipts', 1, '{"scope":"own"}') RETURNING id`, w.team, w.teamGen, app)
	w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, ?)`, collection, retention.Stamp(w.now.Add(-45*day)))
	w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, ?)`, collection, retention.Stamp(w.now.Add(-5*day)))
	if got := w.preview(w.ann, w.team, w.teamGen, 30).Receipt.Count; got != 3 {
		t.Fatalf("count = %d, want the app's own collection's 45 day old record counted too", got)
	}
}

func TestAReceiptIsBoundToTheVersionSoItCannotBeUsedAfterAClearAndASet(t *testing.T) {
	w := newWorld(t)
	w.deleted(w.team, w.teamGen, "records", 40*day)
	old := w.preview(w.ann, w.team, w.teamGen, 30)
	if _, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: &old.Receipt}); err != nil {
		t.Fatal(err)
	}
	cleared, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, Version: 1})
	if err != nil || cleared.KeepDays != nil || cleared.Version != 2 {
		t.Fatalf("clear = %+v %v", cleared, err)
	}
	_, err = w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Version: 2, Receipt: &old.Receipt})
	wantCode(t, err, apierr.CodeSpaceRetentionConfirmationRequired)
	if got := w.scalar(`SELECT version FROM space_retention`); got != 2 {
		t.Fatalf("version = %d", got)
	}
	fresh := w.preview(w.ann, w.team, w.teamGen, 30)
	out, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Version: 2, Receipt: &fresh.Receipt})
	if err != nil || out.Version != 3 || *out.KeepDays != 30 {
		t.Fatalf("set with a fresh receipt = %+v %v", out, err)
	}
}

func TestTheTableKeepsItsRowAndVersionAgainstReplacementAndDeletion(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	w.shorten(20)
	if _, err := w.db.Exec(`INSERT OR REPLACE INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		VALUES (?, ?, ?, 10, 1, '2026-12-20T09:00:00.000Z')`, w.team, w.ws, w.teamGen); err == nil {
		t.Error("INSERT OR REPLACE was accepted")
	}
	if _, err := w.db.Exec(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		VALUES (?, ?, ?, 10, 3, '2026-12-20T09:00:00.000Z') ON CONFLICT (space_id) DO UPDATE SET keep_days = 10`, w.team, w.ws, w.teamGen); err == nil {
		t.Error("an upsert was accepted")
	}
	if _, err := w.db.Exec(`DELETE FROM space_retention WHERE space_id = ?`, w.team); err == nil {
		t.Error("a plain delete was accepted while the space exists")
	}
	if _, err := w.db.Exec(`REPLACE INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		VALUES (?, ?, ?, 10, 1, '2026-12-20T09:00:00.000Z')`, w.team, w.ws, w.teamGen); err == nil {
		t.Error("REPLACE was accepted")
	}
	var days, version int64
	if err := w.db.QueryRow(`SELECT keep_days, version FROM space_retention WHERE space_id = ?`, w.team).Scan(&days, &version); err != nil {
		t.Fatal(err)
	}
	if days != 20 || version != 2 {
		t.Fatalf("the row = %d days, version %d, want 20 days, version 2", days, version)
	}
}

func TestTheWindowGoesWithItsWorkspace(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if w.rows() != 0 {
		t.Fatal("the window outlived its workspace")
	}
}

func TestOnlyAShorterWindowThanTheServersIsAccepted(t *testing.T) {
	w := newWorld(t)
	for _, days := range []int64{90, 91, 36500} {
		_, err := w.svc.Preview(context.Background(), w.ws, w.ann, w.team, w.teamGen, days)
		wantCode(t, err, apierr.CodeSpaceRetentionNotShorter)
		_, err = w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr(days)})
		wantCode(t, err, apierr.CodeSpaceRetentionNotShorter)
	}
	for _, days := range []int64{0, -1, 36501} {
		_, err := w.svc.Preview(context.Background(), w.ws, w.ann, w.team, w.teamGen, days)
		wantCode(t, err, apierr.CodeSpaceRetentionKeep)
		_, err = w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr(days)})
		wantCode(t, err, apierr.CodeSpaceRetentionKeep)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused changes left %d rows and %d audit rows", w.rows(), w.audited())
	}

	w.shorten(60)
	w.server = 45 * day
	_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](50), Version: 1})
	wantCode(t, err, apierr.CodeSpaceRetentionNotShorter)
	got, err := w.svc.Get(context.Background(), w.ws, w.ann, w.team)
	if err != nil || *got.KeepDays != 60 || *got.ServerKeepDays != 45 || *got.EffectiveKeepDays != 45 {
		t.Fatalf("after the server got shorter: %+v %v", got, err)
	}
}

func TestWithTheServerKeepingForeverAnyFiniteWindowIsShorterAndNeedsAReceipt(t *testing.T) {
	w := newWorld(t)
	w.server = 0
	w.deleted(w.team, w.teamGen, "records", 400*day)
	_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](36500)})
	wantCode(t, err, apierr.CodeSpaceRetentionConfirmationRequired)
	out := w.shorten(365)
	if *out.KeepDays != 365 || out.ServerKeepDays != nil || *out.EffectiveKeepDays != 365 {
		t.Fatalf("window = %+v", out)
	}
}

func TestLengtheningWithinTheServersValueOrClearingNeedsNoReceipt(t *testing.T) {
	w := newWorld(t)
	w.deleted(w.team, w.teamGen, "records", 40*day)
	w.shorten(30)
	out, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](60), Version: 1})
	if err != nil || *out.KeepDays != 60 || out.Version != 2 {
		t.Fatalf("lengthen = %+v %v", out, err)
	}
	_, err = w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](50), Version: 2})
	wantCode(t, err, apierr.CodeSpaceRetentionConfirmationRequired)

	out, err = w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, Version: 2})
	if err != nil || out.KeepDays != nil || out.Version != 3 || *out.EffectiveKeepDays != 90 {
		t.Fatalf("clear = %+v %v", out, err)
	}
	if _, ok, err := Lookup(context.Background(), w.db, w.team, w.teamGen); err != nil || ok {
		t.Fatalf("lookup after a clear = %v %v", ok, err)
	}
	audited := w.audited()
	again, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, Version: 3})
	if err != nil || again.Version != 3 || w.audited() != audited {
		t.Fatalf("clearing a clear = %+v %v, %d audit rows", again, err, w.audited())
	}
	p := w.preview(w.ann, w.team, w.teamGen, 30)
	out, err = w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Version: 3, Receipt: &p.Receipt})
	if err != nil || out.Version != 4 {
		t.Fatalf("set after a clear = %+v %v", out, err)
	}
}

func TestSettingTheValueItAlreadyHasChangesAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	audited := w.audited()
	out, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Version: 1})
	if err != nil || out.Version != 1 || w.audited() != audited {
		t.Fatalf("same value = %+v %v, %d audit rows", out, err, w.audited())
	}
}

func TestAStaleVersionIsRefusedWithTheCurrentOne(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	p := w.preview(w.ann, w.team, w.teamGen, 20)
	for _, version := range []int64{0, 2} {
		_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](20), Version: version, Receipt: &p.Receipt})
		wantCode(t, err, apierr.CodeSpaceRetentionChanged)
		var api *apierr.Error
		errors.As(err, &api)
		if api.Params["version"] != int64(1) {
			t.Fatalf("params = %v", api.Params)
		}
	}
	if w.scalar(`SELECT keep_days FROM space_retention`) != 30 || w.audited() != 1 {
		t.Fatal("a stale change was applied")
	}
}

func TestOnlyAnAdminOfTheWorkspaceReadsPreviewsOrSetsAWindowOnItsSharedSpaces(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p := w.preview(w.ann, w.team, w.teamGen, 30)
	change := Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: &p.Receipt}

	for name, actor := range map[string]int64{"a member": w.bob, "nobody": 999} {
		if _, err := w.svc.Get(ctx, w.ws, actor, w.team); err == nil {
			t.Errorf("%s read the window", name)
		}
		if _, err := w.svc.Preview(ctx, w.ws, actor, w.team, w.teamGen, 30); err == nil {
			t.Errorf("%s previewed", name)
		}
		_, err := w.set(actor, w.team, change)
		wantCode(t, err, apierr.CodeAdminOnly)
	}

	for name, space := range map[string]int64{"a private space": w.private, "another workspace's space": w.foreign, "a missing space": 9999} {
		if _, err := w.svc.Get(ctx, w.ws, w.ann, space); err == nil {
			t.Errorf("%s: read", name)
		}
		if _, err := w.svc.Preview(ctx, w.ws, w.ann, space, 1, 30); err == nil {
			t.Errorf("%s: previewed", name)
		}
		_, err := w.set(w.ann, space, Change{SpaceGeneration: 1, KeepDays: ptr[int64](30), Receipt: &p.Receipt})
		wantCode(t, err, apierr.CodeSpaceNotFound)
	}
	if _, err := w.svc.Get(ctx, w.other, w.ann, w.team); err == nil {
		t.Error("workspace two read workspace one's space")
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", w.rows(), w.audited())
	}
}

func TestAStaleGenerationIsRefusedAndALaterSpaceWithTheIDInheritsNothing(t *testing.T) {
	w := newWorld(t)
	_, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen + 1, KeepDays: ptr[int64](30)})
	wantCode(t, err, apierr.CodeSpaceRetentionSpaceChanged)
	_, err = w.svc.Preview(context.Background(), w.ws, w.ann, w.team, w.teamGen+1, 30)
	wantCode(t, err, apierr.CodeSpaceRetentionSpaceChanged)
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", w.rows(), w.audited())
	}

	w.shorten(30)
	w.exec(`DELETE FROM spaces WHERE id = ?`, w.team)
	if w.rows() != 0 {
		t.Fatal("the window outlived its space")
	}
	if _, ok, err := Lookup(context.Background(), w.db, w.team, w.teamGen); err != nil || ok {
		t.Fatalf("lookup after the space went = %v %v", ok, err)
	}
	reused := w.scalar(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Again') RETURNING id`, w.team, w.ws)
	again := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, reused)
	if again == w.teamGen {
		t.Fatal("a removed space's generation was given again")
	}
	got, err := w.svc.Get(context.Background(), w.ws, w.ann, reused)
	if err != nil || got.KeepDays != nil || got.Version != 0 || got.SpaceGeneration != again {
		t.Fatalf("the new space = %+v %v", got, err)
	}
}

func TestTheTableRefusesAWindowForAPrivateSpaceAnotherWorkspaceOrAnotherGeneration(t *testing.T) {
	w := newWorld(t)
	insert := func(space, workspace, generation int64) error {
		_, err := w.db.Exec(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
			VALUES (?, ?, ?, 30, 1, '2026-12-20T09:00:00.000Z')`, space, workspace, generation)
		return err
	}
	if err := insert(w.private, w.ws, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.private)); err == nil {
		t.Error("a private space got a window")
	}
	if err := insert(w.team, w.other, w.teamGen); err == nil {
		t.Error("a window named another workspace")
	}
	if err := insert(w.team, w.ws, w.teamGen+1); err == nil {
		t.Error("a window named another generation")
	}
	if err := insert(w.team, w.ws, w.teamGen); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE space_retention SET space_generation = space_generation + 1`,
		`UPDATE space_retention SET workspace_id = ` + "2",
		`UPDATE space_retention SET keep_days = 0, version = 2`,
		`UPDATE space_retention SET keep_days = 40`,
		`UPDATE space_retention SET keep_days = 40, version = 3`,
	} {
		if _, err := w.db.Exec(q); err == nil {
			t.Errorf("%s was accepted", q)
		}
	}
	if _, err := w.db.Exec(`UPDATE space_retention SET keep_days = 40, version = 2, updated_by = ?`, w.ann); err != nil {
		t.Fatal(err)
	}
}

func TestAChangeReadsTheClockOnceSoNoRecordAgesPastTheCountUncounted(t *testing.T) {
	w := newWorld(t)
	base := w.now
	calls := 0
	w.svc.WithClock(func() time.Time {
		calls++
		return base.Add(time.Duration(calls) * time.Hour)
	})
	p := w.preview(w.ann, w.team, w.teamGen, 30)
	counted := base.Add(2*time.Hour - 30*day)
	collection := w.scalar(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration) VALUES (?, ?, 'bills', 1, '{}') RETURNING id`, w.team, w.teamGen)
	w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, ?)`, collection, retention.Stamp(counted.Add(30*time.Minute)))
	calls = 1
	if _, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, KeepDays: ptr[int64](30), Receipt: &p.Receipt}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("the change read the clock %d times, want once", calls-1)
	}
	windows, err := retention.SpaceWindows(context.Background(), w.db)
	if err != nil || len(windows) != 1 {
		t.Fatalf("%v %v", windows, err)
	}
	if bound := windows[0].Cutoff(base.Add(10 * day)); bound.After(counted) {
		t.Fatalf("the first cleanup cuts at %v, after the %v the count was taken at: a record between them is removed uncounted", bound, counted)
	}
}

func TestAServerShorteningClearsAWindowWithNoPersonAndThePersonsOwnClearKeepsTheirName(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	n, err := ClearNotShorter(context.Background(), tx, w.bob, 30*day, w.now.Add(time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.Get(context.Background(), w.ws, w.ann, w.team)
	if err != nil {
		t.Fatal(err)
	}
	if got.KeepDays != nil || got.Version != 2 || got.UpdatedBy != nil || got.UpdatedAt == nil {
		t.Fatalf("a window cleared by the server: %+v", got)
	}
	if w.scalar(`SELECT actor_id FROM audit_events WHERE action = 'space_retention_changed' ORDER BY id DESC LIMIT 1`) != w.bob {
		t.Fatal("the audit event of the system clear lost its actor")
	}
	w.shorten(20)
	cleared, err := w.set(w.ann, w.team, Change{SpaceGeneration: w.teamGen, Version: 3})
	if err != nil || cleared.UpdatedBy == nil || cleared.UpdatedBy.Name != "Ann" {
		t.Fatalf("a person's clear: %+v %v", cleared, err)
	}
}

func TestTheTableRefusesASettingWithNoPersonAndAcceptsAClearWithNone(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	if _, err := w.db.Exec(`UPDATE space_retention SET keep_days = 10, version = 2, updated_by = NULL WHERE space_id = ?`, w.team); err == nil {
		t.Fatal("a window with days and no person was accepted")
	}
	if _, err := w.db.Exec(`UPDATE space_retention SET keep_days = NULL, version = 2, updated_by = NULL WHERE space_id = ?`, w.team); err != nil {
		t.Fatalf("a clear with no person was refused: %v", err)
	}
}

func TestAWindowShortenedAgainBeforeItsFirstPassEndsIsBoundedAtTheNewVersionsMoment(t *testing.T) {
	w := newWorld(t)
	first := w.shorten(30)
	w.now = w.now.Add(day)
	second := w.shorten(20)
	windows, err := retention.SpaceWindows(context.Background(), w.db)
	if err != nil || len(windows) != 1 {
		t.Fatalf("%v %v", windows, err)
	}
	got := windows[0]
	if !got.Pending() || got.Version != second.Version || got.Version == first.Version || !got.ChangedAt.Equal(w.now) {
		t.Fatalf("window = %+v", got)
	}
	if bound := got.Cutoff(w.now.Add(5 * day)); !bound.Equal(w.now.Add(-20 * day)) {
		t.Fatalf("the first pass cuts at %v, want the new version's moment minus its 20 days", bound)
	}
	w.exec(`INSERT INTO space_retention_passes (space_id, space_generation, finished_version) SELECT id, generation, 2 FROM spaces WHERE id = ?`, w.team)
	w.now = w.now.Add(day)
	w.shorten(10)
	windows, err = retention.SpaceWindows(context.Background(), w.db)
	if err != nil || len(windows) != 1 || !windows[0].Pending() {
		t.Fatalf("%v %v", windows, err)
	}
	if bound := windows[0].Cutoff(w.now.Add(5 * day)); !bound.Equal(w.now.Add(-10 * day)) {
		t.Fatalf("after an ended pass, the next shortening cuts at %v, want its own moment minus 10 days", bound)
	}
}
