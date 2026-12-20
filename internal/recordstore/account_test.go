package recordstore

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
)

func TestADeletedAccountsRowsGoToAllReadersAndManagersOnly(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared, appAt := w.at(w.shared, 0), w.at(w.shared, w.rolesApp)
	w.grant(w.rolesApp, w.admin, access.AppUser)
	w.collection(w.alice, shared, "own", bills(access.ScopeOwn))
	w.collection(w.alice, shared, "all", bills(access.ScopeAll))
	w.collection(w.erin, appAt, "own", bills(access.ScopeOwn))
	gone := w.member(w.ws, "gone", "member")
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.shared, gone)
	w.grant(w.rolesApp, gone, access.AppUser)
	orphan := w.add(gone, shared, "own", map[string]any{"number": "G"})
	w.add(gone, shared, "all", map[string]any{"number": "G"})
	appOrphan := w.add(gone, appAt, "own", map[string]any{"number": "G"})
	w.add(w.alice, shared, "own", map[string]any{"number": "A"})
	w.exec(`DELETE FROM spaces WHERE owner_id = ?`, gone)
	w.exec(`DELETE FROM users WHERE id = ?`, gone)
	cases := []struct {
		name  string
		who   int64
		at    Place
		col   string
		count int64
	}{
		{"an editor, an own collection", w.alice, shared, "own", 0},
		{"a manager, an own collection", w.admin, shared, "own", 1},
		{"a viewer, an all collection", w.bob, shared, "all", 1},
		{"the app's data_manager, an own collection", w.carol, appAt, "own", 0},
		{"a manager with an app user's role, an own collection", w.admin, appAt, "own", 1},
	}
	for _, tc := range cases {
		p, err := w.list(tc.who, tc.at, tc.col, Query{Filters: []Filter{{Field: "number", Op: "=", Value: "G"}}})
		if err != nil || p.Count != tc.count || len(p.Records) != int(tc.count) {
			t.Errorf("%s: %d of %d, %v; want %d", tc.name, len(p.Records), p.Count, err, tc.count)
		}
	}
	records := w.svc.Records()
	if _, err := records.Get(ctx, w.alice, shared, "own", orphan.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("an editor got a deleted account's row: %v", err)
	}
	if _, err := records.Get(ctx, w.carol, appAt, "own", appOrphan.ID); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("a data_manager got a deleted account's row of an own collection: %v", err)
	}
	r, err := records.Update(ctx, Actor{ID: w.admin, Via: ViaAPI}, shared, "own", orphan.ID, 1, map[string]any{"total": 1})
	if err != nil || r.CreatedBy != nil {
		t.Fatalf("a manager's update of a deleted account's row: %+v, %v", r, err)
	}
	if h, err := records.History(ctx, w.admin, shared, "own", orphan.ID); err != nil || len(h) != 2 {
		t.Fatalf("a manager's history of it: %+v, %v", h, err)
	}
	if err := records.Delete(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "own", orphan.ID, 2); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("an editor deleted it: %v", err)
	}
}

func TestRecordsCountTowardTheStorageQuota(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	q := quota.New(w.db, quota.Limits{}, nil)
	w.svc.WithQuota(q)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 5})
	if _, err := w.svc.Records().Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", r.ID, 1, map[string]any{"total": 6}); err != nil {
		t.Fatal(err)
	}
	stored := func() int64 {
		return w.scalar(`SELECT stored_bytes FROM record_collections WHERE space_id = ? AND NOT (app_id IS NOT NULL AND name = 'records')`, w.shared)
	}
	want := w.scalar(`SELECT (SELECT sum(length(data)) FROM records) + (SELECT sum(length(data)) FROM record_history)`)
	if got := stored(); got != want || got == 0 {
		t.Fatalf("stored bytes = %d; want %d", got, want)
	}
	rep, err := q.Usage(ctx, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, sp := range rep.Spaces {
		if sp.ID == w.shared && (sp.Records != want || sp.Total != want) {
			t.Fatalf("the usage report: %+v; want %d", sp, want)
		}
	}
	q.SetLimits(quota.Limits{Workspace: want + 10})
	_, err = w.svc.Records().Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "B"}, "")
	var over *quota.Error
	if !errors.As(err, &over) || over.Scope != quota.ScopeWorkspace {
		t.Fatalf("a create over the workspace's quota: %v", err)
	}
	if _, err := w.svc.Records().Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", r.ID, 2, map[string]any{"total": 7}); !errors.Is(err, quota.ErrExceeded) {
		t.Fatalf("an update over the quota: %v", err)
	}
	if err := w.svc.Records().Delete(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", r.ID, 2); err != nil {
		t.Fatalf("a delete over the quota: %v", err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE deleted_at IS NULL`); n != 0 {
		t.Fatalf("live records = %d", n)
	}
	if _, err := w.svc.Change(ctx, w.alice, at, "invoices", 1, without(bills(access.ScopeAll), "total")); err != nil {
		t.Fatal(err)
	}
	before := stored()
	if _, err := w.svc.Erase(ctx, w.admin, at, "invoices", 2, "total"); err != nil {
		t.Fatal(err)
	}
	if after := stored(); after >= before || after != w.scalar(`SELECT (SELECT sum(length(data)) FROM records) + (SELECT sum(length(data)) FROM record_history)`) {
		t.Fatalf("stored bytes after an erasure: %d, before %d", after, before)
	}
	if _, err := PurgeDeleted(ctx, w.db, cutBefore("9999-12-31T00:00:00.000Z"), 10); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != 0 {
		t.Fatalf("stored bytes after the sweep: %d", got)
	}
	q.SetLimits(quota.Limits{User: 1})
	private := w.at(w.alicePrivate, 0)
	w.collection(w.alice, private, "mine", bills(access.ScopeAll))
	if _, err := w.svc.Records().Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, private, "mine", map[string]any{"number": "P"}, ""); !errors.Is(err, quota.ErrExceeded) {
		t.Fatalf("a create over a private space's quota: %v", err)
	}
}

func TestEveryWriteGivesItsQuotaReservationBack(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	q := quota.New(w.db, quota.Limits{Workspace: 1 << 20}, nil)
	w.svc.WithQuota(q)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A"})
	for i := range 20 {
		if _, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", r.ID, int64(i+1), map[string]any{"total": i}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.svc.Import(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, []Exported{{
		Name: "copied", Declaration: bills(access.ScopeAll), Records: []Record{{Data: map[string]any{"number": "B"}}},
	}}); err != nil {
		t.Fatal(err)
	}
	stored := w.scalar(`SELECT sum(stored_bytes) FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`)
	room := (1 << 20) - stored
	if err := q.CheckDB(ctx, at.Space, room); err != nil {
		t.Fatalf("the quota still holds reservations of finished writes (%d stored, %d asked): %v", stored, room, err)
	}
	if err := q.CheckDB(ctx, at.Space, room+1); err == nil {
		t.Fatal("the quota let a write past its limit")
	}
	q.SetLimits(quota.Limits{Workspace: stored + 400})
	for i := range 20 {
		if _, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", r.ID, int64(i+21), map[string]any{"total": i}); err != nil {
			t.Fatalf("update %d under a quota the stored bytes fit: %v", i, err)
		}
		q.SetLimits(quota.Limits{Workspace: w.scalar(`SELECT sum(stored_bytes) FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`) + 400})
	}
}

func TestAnImportIsBounded(t *testing.T) {
	w := newWorld(t)
	big := make([]Record, MaxImportRecords+1)
	for i := range big {
		big[i] = Record{Data: map[string]any{"number": "x"}}
	}
	_, err := w.svc.Import(context.Background(), Actor{ID: w.alice, Via: ViaAPI}, w.at(w.shared, 0), []Exported{{Name: "big", Declaration: bills(access.ScopeAll), Records: big}})
	wantReason(t, err, "", TooManyRecords)
	if n := w.scalar(`SELECT count(*) FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`); n != 0 {
		t.Fatalf("collections = %d", n)
	}
}

func TestAManagerMayReferToADeletedAccountsRow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared := w.at(w.shared, 0)
	w.collection(w.alice, shared, "own", bills(access.ScopeOwn))
	w.collection(w.alice, shared, "links", decl(access.ScopeAll, map[string]Field{"to": {Type: Ref}}))
	gone := w.member(w.ws, "gone", "member")
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.shared, gone)
	orphan := w.add(gone, shared, "own", map[string]any{"number": "G"})
	w.exec(`DELETE FROM spaces WHERE owner_id = ?`, gone)
	w.exec(`DELETE FROM users WHERE id = ?`, gone)
	records := w.svc.Records()
	if _, err := records.Create(ctx, Actor{ID: w.admin, Via: ViaAPI}, shared, "links", map[string]any{"to": orphan.ID}, ""); err != nil {
		t.Fatalf("a manager's ref to a deleted account's row: %v", err)
	}
	link, err := records.Create(ctx, Actor{ID: w.admin, Via: ViaAPI}, shared, "links", map[string]any{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := records.Update(ctx, Actor{ID: w.admin, Via: ViaAPI}, shared, "links", link.ID, link.Version, map[string]any{"to": orphan.ID}); err != nil {
		t.Fatalf("a manager's update to a ref of a deleted account's row: %v", err)
	}
	_, err = records.Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "links", map[string]any{"to": orphan.ID}, "")
	wantReason(t, err, "to", BadRef)
}

func TestAnOrganizationDefaultStricterThanTheServersLimitsRecordWrites(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	q := quota.New(w.db, quota.Limits{}, nil)
	w.svc.WithQuota(q)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 5})
	stored := w.scalar(`SELECT sum(stored_bytes) FROM record_collections WHERE space_id = ?`, w.shared)
	w.exec(`INSERT INTO organizations (id, name, created_at) VALUES (1, 'O', '2026-01-01T00:00:00.000Z')`)
	w.exec(`INSERT INTO organization_defaults (organization_id, storage_quota_workspace, updated_at) VALUES (1, ?, '2026-01-01T00:00:00.000Z')`, stored+10)
	if _, err := w.svc.Records().Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "B"}, ""); err != nil {
		t.Fatalf("a workspace outside the organization was limited: %v", err)
	}
	w.exec(`INSERT INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (?, 1, '2026-01-01T00:00:00.000Z')`, w.ws)
	_, err := w.svc.Records().Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "C"}, "")
	var over *quota.Error
	if !errors.As(err, &over) || over.Scope != quota.ScopeWorkspace || over.Limit != stored+10 {
		t.Fatalf("a write past the organization's default: %v", err)
	}
}
