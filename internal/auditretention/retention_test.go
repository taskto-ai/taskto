package auditretention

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
	t      *testing.T
	db     *sql.DB
	svc    *Service
	now    time.Time
	server time.Duration
	ws     int64
	other  int64
	ann    int64
	bob    int64
	cat    int64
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
	w := &world{t: t, db: d, now: time.Now().UTC().Truncate(time.Millisecond), server: 365 * day}
	policy := func(context.Context, retention.Querier) (retention.Decision, error) {
		return retention.Decision{Keep: w.server}, nil
	}
	w.svc = New(d, key, policy).WithClock(func() time.Time { return w.now })
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.cat = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('cat@example.com', 'Cat', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	for _, ws := range []int64{w.ws, w.other} {
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, ws, w.ann)
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws, w.bob)
	}
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.cat)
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

func (w *world) event(workspace int64, ago time.Duration) {
	w.t.Helper()
	w.exec(`INSERT INTO audit_events (at, workspace_id, action) VALUES (?, ?, 'logout')`, retention.Stamp(w.now.Add(-ago)), workspace)
}

func (w *world) set(actor int64, in Change) (Window, error) {
	return w.setIn(w.ws, actor, in)
}

func (w *world) setIn(workspace, actor int64, in Change) (Window, error) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	out, err := w.svc.SetTx(context.Background(), tx, workspace, actor, in)
	if err != nil {
		_ = tx.Rollback()
		return Window{}, err
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return out, nil
}

func (w *world) preview(actor, days int64) Preview {
	w.t.Helper()
	p, err := w.svc.Preview(context.Background(), w.ws, actor, days)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) rows() int64 { return w.scalar(`SELECT count(*) FROM workspace_audit_retention`) }

func (w *world) audited() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'audit_retention_changed'`)
}

func (w *world) shorten(days int64) Window {
	w.t.Helper()
	current, err := w.svc.Get(context.Background(), w.ws, w.ann)
	if err != nil {
		w.t.Fatal(err)
	}
	p := w.preview(w.ann, days)
	out, err := w.set(w.ann, Change{KeepDays: ptr(days), Version: current.Version, Receipt: &p.Receipt})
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
	w.event(w.ws, 40*day)
	w.event(w.ws, 10*day)

	_, err := w.set(w.ann, Change{KeepDays: ptr[int64](30)})
	wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)
	var api *apierr.Error
	errors.As(err, &api)
	if api.Params["count"] != int64(1) {
		t.Fatalf("params = %v", api.Params)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("a refused change left %d rows and %d audit rows", w.rows(), w.audited())
	}

	p := w.preview(w.ann, 30)
	if p.KeepDays != 30 || p.Receipt.Count != 1 || p.Receipt.Receipt == "" {
		t.Fatalf("preview = %+v", p)
	}
	out, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &p.Receipt})
	if err != nil {
		t.Fatal(err)
	}
	if out.KeepDays == nil || *out.KeepDays != 30 || out.Version != 1 || *out.ServerKeepDays != 365 || *out.EffectiveKeepDays != 30 || out.UpdatedBy == nil || out.UpdatedBy.Name != "Ann" {
		t.Fatalf("window = %+v", out)
	}
	var details, target string
	var workspace, targetID int64
	if err := w.db.QueryRow(`SELECT details, target_type, workspace_id, target_id FROM audit_events WHERE action = 'audit_retention_changed'`).Scan(&details, &target, &workspace, &targetID); err != nil {
		t.Fatal(err)
	}
	if w.audited() != 1 || target != "workspace" || workspace != w.ws || targetID != w.ws || details != `{"keep_days":30}` {
		t.Fatalf("audit row = %s %s %d %d", target, details, workspace, targetID)
	}
}

func TestAReceiptIsBoundToTheAdminTheWorkspaceTheDaysTheVersionAndTheCount(t *testing.T) {
	w := newWorld(t)
	w.event(w.ws, 40*day)
	w.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)

	good := w.preview(w.ann, 30)
	forged := Receipt{Count: good.Receipt.Count, Receipt: strings.Repeat("0", len(good.Receipt.Receipt))}
	bobs := w.preview(w.bob, 30)
	otherDays := w.preview(w.ann, 31)
	elsewhere, err := w.svc.Preview(context.Background(), w.other, w.ann, 30)
	if err != nil {
		t.Fatal(err)
	}
	lowered := Receipt{Count: 0, Receipt: good.Receipt.Receipt}
	for name, r := range map[string]*Receipt{
		"none": nil, "forged": &forged, "another admin's": &bobs.Receipt, "another workspace's": &elsewhere.Receipt,
		"another number of days": &otherDays.Receipt, "a count lowered by hand": &lowered, "not hex": {Count: 1, Receipt: "zz"},
	} {
		_, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: r})
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused changes left %d rows and %d audit rows", w.rows(), w.audited())
	}

	if _, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &good.Receipt}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.set(w.ann, Change{Version: 1}); err != nil {
		t.Fatal(err)
	}
	_, err = w.set(w.ann, Change{KeepDays: ptr[int64](30), Version: 2, Receipt: &good.Receipt})
	wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)
	if got := w.scalar(`SELECT version FROM workspace_audit_retention`); got != 2 {
		t.Fatalf("version = %d", got)
	}
	fresh := w.preview(w.ann, 30)
	if out, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Version: 2, Receipt: &fresh.Receipt}); err != nil || out.Version != 3 {
		t.Fatalf("set with a fresh receipt = %+v %v", out, err)
	}
}

func TestAReceiptCountedBeforeTheCountGrewIsRefusedWhenSaving(t *testing.T) {
	w := newWorld(t)
	w.event(w.ws, 40*day)
	old := w.preview(w.ann, 30)
	w.event(w.ws, 50*day)
	_, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &old.Receipt})
	wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatal("a preview that no longer holds was accepted")
	}
	fresh := w.preview(w.ann, 30)
	if fresh.Receipt.Count != 2 {
		t.Fatalf("count = %d", fresh.Receipt.Count)
	}
	if _, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &fresh.Receipt}); err != nil {
		t.Fatal(err)
	}
}

func TestAReceiptThatCountedMoreThanIsNowThereIsStillAccepted(t *testing.T) {
	w := newWorld(t)
	w.event(w.ws, 40*day)
	w.event(w.ws, 50*day)
	p := w.preview(w.ann, 30)
	w.exec(`DELETE FROM audit_events WHERE workspace_id = ? AND at < ?`, w.ws, retention.Stamp(w.now.Add(-45*day)))
	if _, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &p.Receipt}); err != nil {
		t.Fatalf("a count that shrank was refused: %v", err)
	}
}

func TestThePreviewCountsOnlyThisWorkspacesEventsOlderThanTheWindowThatNoHoldCovers(t *testing.T) {
	w := newWorld(t)
	w.event(w.ws, 40*day)
	w.event(w.ws, 31*day)
	w.event(w.ws, 29*day)
	w.event(w.other, 400*day)
	w.exec(`INSERT INTO audit_events (at, action) VALUES (?, 'logout')`, retention.Stamp(w.now.Add(-400*day)))
	if got := w.preview(w.ann, 30).Receipt.Count; got != 2 {
		t.Fatalf("count = %d, want the 40 and 31 day old events of this workspace", got)
	}

	w.exec(`INSERT INTO legal_holds (workspace_id, kind, range_from, range_to) VALUES (?, 'audit_range', ?, ?)`,
		w.ws, retention.Stamp(w.now.Add(-45*day)), retention.Stamp(w.now.Add(-35*day)))
	if got := w.preview(w.ann, 30).Receipt.Count; got != 1 {
		t.Fatalf("count = %d, want the held 40 day old event left out", got)
	}
}

func TestTheTableKeepsItsRowAndVersionAgainstReplacementAndDeletion(t *testing.T) {
	w := newWorld(t)
	w.shorten(60)
	w.shorten(40)
	stamp := retention.Stamp(w.now)
	if _, err := w.db.Exec(`INSERT OR REPLACE INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, 45, 1, ?)`, w.ws, stamp); err == nil {
		t.Error("INSERT OR REPLACE was accepted")
	}
	if _, err := w.db.Exec(`INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, 45, 3, ?)
		ON CONFLICT (workspace_id) DO UPDATE SET keep_days = 45`, w.ws, stamp); err == nil {
		t.Error("an upsert was accepted")
	}
	if _, err := w.db.Exec(`REPLACE INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, 45, 1, ?)`, w.ws, stamp); err == nil {
		t.Error("REPLACE was accepted")
	}
	if _, err := w.db.Exec(`DELETE FROM workspace_audit_retention WHERE workspace_id = ?`, w.ws); err == nil {
		t.Error("a plain delete was accepted while the workspace exists")
	}
	for _, q := range []string{
		`UPDATE workspace_audit_retention SET workspace_id = ` + "999",
		`UPDATE workspace_audit_retention SET keep_days = 0, version = 3`,
		`UPDATE workspace_audit_retention SET keep_days = 40`,
		`UPDATE workspace_audit_retention SET keep_days = 40, version = 4`,
		`UPDATE workspace_audit_retention SET keep_days = 40, version = 1`,
		`UPDATE workspace_audit_retention SET keep_days = 40, version = 3, updated_by = NULL`,
	} {
		if _, err := w.db.Exec(q); err == nil {
			t.Errorf("%s was accepted", q)
		}
	}
	var days, version int64
	if err := w.db.QueryRow(`SELECT keep_days, version FROM workspace_audit_retention WHERE workspace_id = ?`, w.ws).Scan(&days, &version); err != nil {
		t.Fatal(err)
	}
	if days != 40 || version != 2 {
		t.Fatalf("the row = %d days, version %d, want 40 days, version 2", days, version)
	}
	if _, err := w.db.Exec(`UPDATE workspace_audit_retention SET keep_days = NULL, version = 3, updated_by = NULL`); err != nil {
		t.Fatalf("a clear with no person was refused: %v", err)
	}
}

func TestThePassesRowOnlyMovesForwardAndNeverToAVersionTheWindowLacks(t *testing.T) {
	w := newWorld(t)
	w.shorten(60)
	w.shorten(40)
	if _, err := w.db.Exec(`INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 3)`, w.ws); err == nil {
		t.Error("a pass of a version the window doesn't have was accepted")
	}
	w.exec(`INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 1)`, w.ws)
	for _, q := range []string{
		`INSERT OR REPLACE INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 2)`,
		`REPLACE INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 2)`,
	} {
		if _, err := w.db.Exec(q, w.ws); err == nil {
			t.Errorf("%s was accepted", q)
		}
	}
	for _, q := range []string{
		`UPDATE workspace_audit_retention_passes SET finished_version = 1`,
		`UPDATE workspace_audit_retention_passes SET finished_version = 3`,
		`UPDATE workspace_audit_retention_passes SET workspace_id = 999`,
		`DELETE FROM workspace_audit_retention_passes`,
	} {
		if _, err := w.db.Exec(q); err == nil {
			t.Errorf("%s was accepted", q)
		}
	}
	w.exec(`UPDATE workspace_audit_retention_passes SET finished_version = 2`)
}

func TestTheWindowAndItsPassesGoWithTheirWorkspace(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	w.exec(`INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 1)`, w.ws)
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws)
	if w.rows() != 0 || w.scalar(`SELECT count(*) FROM workspace_audit_retention_passes`) != 0 {
		t.Fatal("the window outlived its workspace")
	}
}

func TestOnlyAShorterWindowThanTheServersIsAccepted(t *testing.T) {
	w := newWorld(t)
	for _, days := range []int64{365, 366, 36500} {
		_, err := w.svc.Preview(context.Background(), w.ws, w.ann, days)
		wantCode(t, err, apierr.CodeAuditRetentionNotShorter)
		_, err = w.set(w.ann, Change{KeepDays: ptr(days)})
		wantCode(t, err, apierr.CodeAuditRetentionNotShorter)
	}
	for _, days := range []int64{0, -1, 36501} {
		_, err := w.svc.Preview(context.Background(), w.ws, w.ann, days)
		wantCode(t, err, apierr.CodeAuditRetentionKeep)
		_, err = w.set(w.ann, Change{KeepDays: ptr(days)})
		wantCode(t, err, apierr.CodeAuditRetentionKeep)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused changes left %d rows and %d audit rows", w.rows(), w.audited())
	}

	w.shorten(60)
	w.server = 45 * day
	_, err := w.set(w.ann, Change{KeepDays: ptr[int64](50), Version: 1})
	wantCode(t, err, apierr.CodeAuditRetentionNotShorter)
	got, err := w.svc.Get(context.Background(), w.ws, w.ann)
	if err != nil || *got.KeepDays != 60 || *got.ServerKeepDays != 45 || *got.EffectiveKeepDays != 45 {
		t.Fatalf("after the server got shorter: %+v %v", got, err)
	}
}

func TestAWindowBelowThe30DayFloorIsRefusedWithItsOwnCodeAndLeavesNothing(t *testing.T) {
	w := newWorld(t)
	for _, days := range []int64{1, 7, 29} {
		_, err := w.svc.Preview(context.Background(), w.ws, w.ann, days)
		wantCode(t, err, apierr.CodeAuditRetentionFloor)
		_, err = w.set(w.ann, Change{KeepDays: ptr(days)})
		wantCode(t, err, apierr.CodeAuditRetentionFloor)
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused changes left %d rows and %d audit rows", w.rows(), w.audited())
	}
	if _, err := w.db.Exec(`INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at) VALUES (?, 29, 1, ?)`, w.ws, retention.Stamp(w.now)); err == nil {
		t.Fatal("the table accepted a window below the floor")
	}
	if got := w.shorten(MinDays); *got.KeepDays != MinDays {
		t.Fatalf("the floor itself was refused: %+v", got)
	}
}

func TestTheReceiptIsBoundToTheEffectiveValueBeforeTheChange(t *testing.T) {
	w := newWorld(t)
	w.event(w.ws, 40*day)
	old := w.preview(w.ann, 30)
	w.server = 200 * day
	_, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &old.Receipt})
	wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("a receipt of another value before was accepted: %d rows, %d audit rows", w.rows(), w.audited())
	}
	fresh := w.preview(w.ann, 30)
	if _, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &fresh.Receipt}); err != nil {
		t.Fatal(err)
	}
}

func TestWithTheServerKeepingForeverAnyFiniteWindowIsShorterAndNeedsAReceipt(t *testing.T) {
	w := newWorld(t)
	w.server = 0
	w.event(w.ws, 400*day)
	_, err := w.set(w.ann, Change{KeepDays: ptr[int64](36500)})
	wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)
	out := w.shorten(365)
	if *out.KeepDays != 365 || out.ServerKeepDays != nil || *out.EffectiveKeepDays != 365 {
		t.Fatalf("window = %+v", out)
	}
}

func TestLengtheningWithinTheServersValueOrClearingNeedsNoReceipt(t *testing.T) {
	w := newWorld(t)
	w.event(w.ws, 40*day)
	w.shorten(30)
	out, err := w.set(w.ann, Change{KeepDays: ptr[int64](60), Version: 1})
	if err != nil || *out.KeepDays != 60 || out.Version != 2 {
		t.Fatalf("lengthen = %+v %v", out, err)
	}
	_, err = w.set(w.ann, Change{KeepDays: ptr[int64](50), Version: 2})
	wantCode(t, err, apierr.CodeAuditRetentionConfirmationRequired)

	audited := w.audited()
	out, err = w.set(w.ann, Change{Version: 2})
	if err != nil || out.KeepDays != nil || out.Version != 3 || *out.EffectiveKeepDays != 365 {
		t.Fatalf("clear = %+v %v", out, err)
	}
	if w.audited() != audited+1 {
		t.Fatal("a clear recorded no audit event")
	}
	audited = w.audited()
	again, err := w.set(w.ann, Change{Version: 3})
	if err != nil || again.Version != 3 || w.audited() != audited {
		t.Fatalf("clearing a clear = %+v %v, %d audit rows", again, err, w.audited())
	}
}

func TestSettingTheValueItAlreadyHasChangesAndRecordsNothing(t *testing.T) {
	w := newWorld(t)
	w.shorten(30)
	audited := w.audited()
	out, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Version: 1})
	if err != nil || out.Version != 1 || w.audited() != audited {
		t.Fatalf("same value = %+v %v, %d audit rows", out, err, w.audited())
	}
}

func TestAStaleVersionIsRefusedWithTheCurrentOne(t *testing.T) {
	w := newWorld(t)
	w.shorten(60)
	p := w.preview(w.ann, 40)
	for _, version := range []int64{0, 2} {
		_, err := w.set(w.ann, Change{KeepDays: ptr[int64](40), Version: version, Receipt: &p.Receipt})
		wantCode(t, err, apierr.CodeAuditRetentionChanged)
		var api *apierr.Error
		errors.As(err, &api)
		if api.Params["version"] != int64(1) {
			t.Fatalf("params = %v", api.Params)
		}
	}
	if w.scalar(`SELECT keep_days FROM workspace_audit_retention`) != 60 || w.audited() != 1 {
		t.Fatal("a stale change was applied")
	}
}

func TestOnlyAnAdminOfTheWorkspaceReadsPreviewsOrSetsItsWindow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	p := w.preview(w.ann, 30)
	change := Change{KeepDays: ptr[int64](30), Receipt: &p.Receipt}

	for name, actor := range map[string]int64{"a member": w.bob, "nobody": 999, "an admin of another workspace": w.cat} {
		if _, err := w.svc.Get(ctx, w.ws, actor); err == nil {
			t.Errorf("%s read the window", name)
		}
		if _, err := w.svc.Preview(ctx, w.ws, actor, 30); err == nil {
			t.Errorf("%s previewed", name)
		}
		_, err := w.set(actor, change)
		wantCode(t, err, apierr.CodeAdminOnly)
	}
	if _, err := w.setIn(w.other, w.ann, Change{KeepDays: ptr[int64](30), Receipt: &p.Receipt}); err == nil {
		t.Error("a receipt of one workspace set the window of another")
	}
	if w.rows() != 0 || w.audited() != 0 {
		t.Fatalf("refused requests left %d rows and %d audit rows", w.rows(), w.audited())
	}
}

func TestAChangeReadsTheClockOnceSoNoEventAgesPastTheCountUncounted(t *testing.T) {
	w := newWorld(t)
	base := w.now
	calls := 0
	w.svc.WithClock(func() time.Time {
		calls++
		return base.Add(time.Duration(calls) * time.Hour)
	})
	p := w.preview(w.ann, 30)
	counted := base.Add(2*time.Hour - 30*day)
	w.exec(`INSERT INTO audit_events (at, workspace_id, action) VALUES (?, ?, 'logout')`, retention.Stamp(counted.Add(30*time.Minute)), w.ws)
	calls = 1
	if _, err := w.set(w.ann, Change{KeepDays: ptr[int64](30), Receipt: &p.Receipt}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("the change read the clock %d times, want once", calls-1)
	}
	windows, err := retention.WorkspaceWindows(context.Background(), w.db)
	if err != nil || len(windows) != 1 {
		t.Fatalf("%v %v", windows, err)
	}
	if bound := windows[0].Cutoff(base.Add(10 * day)); bound.After(counted) {
		t.Fatalf("the first sweep cuts at %v, after the %v the count was taken at", bound, counted)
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
	got, err := w.svc.Get(context.Background(), w.ws, w.ann)
	if err != nil {
		t.Fatal(err)
	}
	if got.KeepDays != nil || got.Version != 2 || got.UpdatedBy != nil || got.UpdatedAt == nil {
		t.Fatalf("a window cleared by the server: %+v", got)
	}
	var actor int64
	var details string
	if err := w.db.QueryRow(`SELECT actor_id, details FROM audit_events WHERE action = 'audit_retention_changed' ORDER BY id DESC LIMIT 1`).Scan(&actor, &details); err != nil {
		t.Fatal(err)
	}
	if actor != w.bob || details != `{"cleared":true,"server_shortened":true}` {
		t.Fatalf("the audit event of the system clear: actor %d, %s", actor, details)
	}
	w.shorten(40)
	cleared, err := w.set(w.ann, Change{Version: 3})
	if err != nil || cleared.UpdatedBy == nil || cleared.UpdatedBy.Name != "Ann" {
		t.Fatalf("a person's clear: %+v %v", cleared, err)
	}
}

func TestAServerShorteningLeavesAWindowThatIsStillShorterAndClearsNoneOfAnotherWorkspaceUnlessItAlsoExceeds(t *testing.T) {
	w := newWorld(t)
	w.shorten(40)
	w.exec(`INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at, updated_by) VALUES (?, 90, 1, ?, ?)`, w.other, retention.Stamp(w.now), w.ann)
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	n, err := ClearNotShorter(context.Background(), tx, w.bob, 60*day, w.now)
	if err != nil || n != 1 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := w.scalar(`SELECT keep_days FROM workspace_audit_retention WHERE workspace_id = ?`, w.ws); got != 40 {
		t.Fatalf("a window still shorter than the server was changed to %d", got)
	}
	var days sql.NullInt64
	if err := w.db.QueryRow(`SELECT keep_days FROM workspace_audit_retention WHERE workspace_id = ?`, w.other).Scan(&days); err != nil || days.Valid {
		t.Fatalf("the window the server no longer exceeds is %v, %v", days, err)
	}
}
