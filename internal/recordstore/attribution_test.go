package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
)

func (w *world) collectionID(at Place, name string) int64 {
	return w.scalar(`SELECT id FROM record_collections WHERE space_id = ? AND ifnull(app_id, 0) = ? AND name = ?`, at.Space.ID, at.AppID, name)
}

func (w *world) system(fn func(sw *SystemWriter) error) error {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	sw := w.svc.SystemWriter(tx)
	defer sw.Release()
	if err := fn(sw); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func TestEveryChangeKeepsWhoMadeItAndThroughWhat(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, w.rolesApp)
	w.collection(w.erin, at, "all", bills(access.ScopeAll))
	records := w.svc.Records()
	agent := Actor{ID: w.alice, Via: ViaAgent, Token: "laptop: Claude Code", Action: "add_bill"}
	r, err := records.Create(ctx, agent, at, "all", map[string]any{"number": "A"}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := Attribution{Via: ViaAgent, Token: "laptop: Claude Code", Action: "add_bill"}
	if r.Created != want || r.Updated != want || *r.UpdatedBy != w.alice || r.Deleted != nil {
		t.Fatalf("a create's attribution: %+v %+v", r.Created, r.Updated)
	}
	r, err = records.Update(ctx, Actor{ID: w.carol, Via: ViaApp, Action: "mark_paid"}, at, "all", r.ID, 1, map[string]any{"paid": true})
	if err != nil || r.Created != want || r.Updated != (Attribution{Via: ViaApp, Action: "mark_paid"}) || *r.UpdatedBy != w.carol {
		t.Fatalf("an update's attribution: %+v, %v", r, err)
	}
	if err := records.Delete(ctx, Actor{ID: w.carol, Via: ViaCLI, Token: "script"}, at, "all", r.ID, 2); err != nil {
		t.Fatal(err)
	}
	gone, err := w.list(w.carol, at, "all", Query{Deleted: true})
	if err != nil || len(gone.Records) != 1 || *gone.Records[0].Deleted != (Attribution{Via: ViaCLI, Token: "script"}) {
		t.Fatalf("a delete's attribution: %+v, %v", gone, err)
	}
	back, err := records.Restore(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 3)
	if err != nil || back.Updated != (Attribution{Via: ViaApp}) || *back.UpdatedBy != w.alice || back.Deleted != nil {
		t.Fatalf("a restore's attribution: %+v, %v", back, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ? AND deleted_via IS NULL AND deleted_token IS NULL AND deleted_action IS NULL`, r.ID); n != 1 {
		t.Fatal("a restore kept the delete's attribution")
	}
	h, err := records.History(ctx, w.carol, at, "all", r.ID)
	if err != nil || len(h) != 4 {
		t.Fatalf("history: %+v, %v", h, err)
	}
	if e := h[0]; e.Token != "laptop: Claude Code" || e.Action != "add_bill" || e.Via != ViaAgent || *e.Actor != w.alice {
		t.Fatalf("the create's entry: %+v", e)
	}
	if e := h[1]; e.Action != "mark_paid" || e.Token != "" || *e.Actor != w.carol {
		t.Fatalf("the update's entry: %+v", e)
	}
	if e := h[2]; e.Op != "delete" || e.Token != "script" || e.Via != ViaCLI {
		t.Fatalf("the delete's entry: %+v", e)
	}
	for _, bad := range []Actor{
		{ID: w.alice, Via: ViaApp, Token: strings.Repeat("x", 513)},
		{ID: w.alice, Via: ViaApp, Action: "Add Bill"},
		{ID: w.alice, Via: ViaApp, Action: strings.Repeat("a", 65)},
		{ID: w.alice, Via: ViaApp, Token: "laptop\nAdmin"},
		{ID: w.alice, Via: ViaApp, Token: "laptop\u202eright to left"},
		{ID: w.alice, Via: ViaApp, Token: "tab\there"},
		{ID: w.alice, Via: ViaApp, Token: "line\u2028break"},
		{ID: w.alice, Via: ViaApp, Token: "\xff"},
	} {
		var e *Error
		if _, err := records.Create(ctx, bad, at, "all", map[string]any{"number": "X"}, ""); !errors.As(err, &e) || e.Reason != BadActor {
			t.Errorf("a create by %+v: %v", bad, err)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("a refused actor wrote a record: %d", n)
	}
}

func TestAnUpdateThatChangesNothingKeepsTheVersion(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "all", bills(access.ScopeAll))
	r := w.add(w.alice, at, "all", map[string]any{"number": "A", "total": 5})
	same, err := w.svc.Records().Update(ctx, Actor{ID: w.carol, Via: ViaApp}, at, "all", r.ID, 1, map[string]any{"total": 5, "number": "A"})
	if err != nil || same.Version != 1 || *same.UpdatedBy != w.alice {
		t.Fatalf("a no-op update: %+v, %v", same, err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); n != 1 {
		t.Fatalf("a no-op update left %d history rows", n)
	}
}

func TestAHistoryKeepsItsNewestRevisions(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "all", bills(access.ScopeAll))
	records := w.svc.Records()
	by := Actor{ID: w.alice, Via: ViaApp}
	r := w.add(w.alice, at, "all", map[string]any{"number": "A"})
	other := w.add(w.alice, at, "all", map[string]any{"number": "B"})
	w.exec(`UPDATE records SET version = ? WHERE id = ?`, MaxRevisions, r.ID)
	w.exec(`WITH RECURSIVE v(n) AS (SELECT 2 UNION ALL SELECT n + 1 FROM v WHERE n < ?)
		INSERT INTO record_history (record_id, collection_id, op, data, version, via)
		SELECT h.record_id, h.collection_id, 'update', h.data, v.n, h.via FROM record_history h, v WHERE h.record_id = ?`, MaxRevisions, r.ID)
	kept := func(want, oldest int64) {
		t.Helper()
		if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); n != want {
			t.Fatalf("revisions kept: %d; want %d", n, want)
		}
		if n := w.scalar(`SELECT min(version) FROM record_history WHERE record_id = ?`, r.ID); n != oldest {
			t.Fatalf("the oldest revision kept: %d; want %d", n, oldest)
		}
	}
	kept(MaxRevisions, 1)
	if _, err := records.Update(ctx, by, at, "all", r.ID, MaxRevisions, map[string]any{"total": 1}); err != nil {
		t.Fatal(err)
	}
	kept(MaxRevisions, 2)
	if err := records.Delete(ctx, by, at, "all", r.ID, MaxRevisions+1); err != nil {
		t.Fatal(err)
	}
	kept(MaxRevisions, 3)
	if _, err := records.Restore(ctx, by, at, "all", r.ID, MaxRevisions+2); err != nil {
		t.Fatal(err)
	}
	kept(MaxRevisions, 4)
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, other.ID); n != 1 {
		t.Fatal("the cap removed another record's history")
	}
	want := w.scalar(`SELECT (SELECT sum(length(data)) FROM records) + (SELECT sum(length(data)) FROM record_history)`)
	if got := w.scalar(`SELECT stored_bytes FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`); got != want {
		t.Fatalf("stored bytes %d; the rows hold %d", got, want)
	}
}

func TestAPurgedRecordsIDIsNeverGivenAgain(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "all", bills(access.ScopeAll))
	r := w.add(w.alice, at, "all", map[string]any{"number": "A"})
	if err := w.svc.Records().Delete(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "all", r.ID, 1); err != nil {
		t.Fatal(err)
	}
	if n, err := PurgeDeleted(ctx, w.db, cutBefore("9999-12-31T00:00:00.000Z"), 10); err != nil || n != 1 {
		t.Fatalf("purged %d, %v", n, err)
	}
	if again := w.add(w.alice, at, "all", map[string]any{"number": "B"}); again.ID <= r.ID {
		t.Fatalf("a purged record's id %d was given again as %d", r.ID, again.ID)
	}
}

func TestTheSystemWriterKeepsItsSourceAndTheCollectionsRules(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, w.rolesApp)
	w.collection(w.erin, at, "all", plus(bills(access.ScopeAll), "pin", Field{Type: String, WriteOnly: true}))
	w.collection(w.alice, w.at(w.shared, 0), "tasks", decl(access.ScopeAll, map[string]Field{"owner": {Type: Ref}}))
	col, tasks := w.collectionID(at, "all"), w.collectionID(w.at(w.shared, 0), "tasks")
	publication := w.scalar(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title, created_by)
		VALUES (?, ?, ?, 'app_form', 'x', 'h', 'h', 'Form', ?) RETURNING id`, w.ws, w.shared, at.Space.Generation, w.alice)
	var paid, form Record
	err := w.system(func(sw *SystemWriter) (err error) {
		if paid, err = sw.Create(ctx, col, map[string]any{"number": "P", "pin": "1"}, System{Integration: 7, Action: "payment.succeeded"}); err != nil {
			return err
		}
		form, err = sw.Create(ctx, col, map[string]any{"number": "F"}, System{Publication: publication, Action: "form.submit"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if paid.CreatedBy != nil || paid.Created != (Attribution{Via: ViaApp, Action: "payment.succeeded", System: "integration:7"}) || paid.Data["pin"] != "1" {
		t.Fatalf("an integration's create: %+v", paid)
	}
	if form.Created.Publication != publication || form.Created.System != "" {
		t.Fatalf("a public form's create: %+v", form.Created)
	}
	var updated Record
	if err := w.system(func(sw *SystemWriter) (err error) {
		updated, err = sw.Update(ctx, col, paid.ID, 1, map[string]any{"paid": true}, System{Effect: 3, Action: "agent.done"})
		return err
	}); err != nil || updated.Version != 2 || updated.UpdatedBy != nil || updated.Updated.Effect != 3 || updated.Created.System != "integration:7" {
		t.Fatalf("an agent effect's update: %+v, %v", updated, err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ? AND actor IS NULL AND effect = 3 AND action = 'agent.done'`, paid.ID); n != 1 {
		t.Fatal("the update's history row lost its source")
	}
	for name, bad := range map[string]System{
		"no source":              {Action: "x"},
		"two sources":            {Integration: 1, Publication: publication, Action: "x"},
		"no action":              {Integration: 1},
		"an effect creates":      {Effect: 1, Action: "x"},
		"a negative integration": {Integration: -1, Effect: 2, Action: "x"},
	} {
		var e *Error
		if err := w.system(func(sw *SystemWriter) error {
			_, err := sw.Create(ctx, col, map[string]any{"number": "X"}, bad)
			return err
		}); !errors.As(err, &e) || e.Reason != BadActor {
			t.Errorf("%s: %v", name, err)
		}
	}
	var e *Error
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Update(ctx, col, paid.ID, 2, map[string]any{"paid": false}, System{Publication: publication, Action: "x"})
		return err
	}); !errors.As(err, &e) || e.Reason != BadActor {
		t.Fatalf("a publication's update: %v", err)
	}
	for name, fields := range map[string]map[string]any{
		"an unknown field":   {"number": "X", "nope": 1},
		"a missing required": {"total": 1},
	} {
		if err := w.system(func(sw *SystemWriter) error {
			_, err := sw.Create(ctx, col, fields, System{Integration: 1, Action: "x"})
			return err
		}); !errors.As(err, &e) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Create(ctx, tasks, map[string]any{"owner": paid.ID}, System{Integration: 1, Action: "x"})
		return err
	}); err != nil {
		t.Fatalf("a ref to a record of the same space: %v", err)
	}
	elsewhere := w.at(w.alicePrivate, 0)
	w.collection(w.alice, elsewhere, "mine", bills(access.ScopeAll))
	theirs := w.add(w.alice, elsewhere, "mine", map[string]any{"number": "Z"})
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Create(ctx, tasks, map[string]any{"owner": theirs.ID}, System{Integration: 1, Action: "x"})
		return err
	}); !errors.As(err, &e) || e.Reason != BadRef {
		t.Fatalf("a ref to another space's record: %v", err)
	}
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Update(ctx, col, paid.ID, 2, map[string]any{}, System{Integration: 1, Action: "x"})
		return err
	}); !errors.As(err, &e) || e.Reason != NoChange {
		t.Fatalf("an update that sets nothing: %v", err)
	}
	away := w.scalar(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title, created_by)
		SELECT ?, id, generation, 'app_form', 'x', 'h2', 'h', 'Form', ? FROM spaces WHERE id = ? RETURNING id`, w.ws, w.alice, w.alicePrivate)
	for name, p := range map[string]int64{"another space's": away, "an unknown": away + 100} {
		if err := w.system(func(sw *SystemWriter) error {
			_, err := sw.Create(ctx, col, map[string]any{"number": "X"}, System{Publication: p, Action: "form.submit"})
			return err
		}); !errors.As(err, &e) || e.Reason != BadPublication {
			t.Errorf("a create by %s publication: %v", name, err)
		}
	}
	w.exec(`UPDATE spaces SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.shared)
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Create(ctx, col, map[string]any{"number": "X"}, System{Integration: 1, Action: "x"})
		return err
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a system write into an archived space: %v", err)
	}
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Update(ctx, col, paid.ID, 2, map[string]any{"paid": false}, System{Integration: 1, Action: "x"})
		return err
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a system update in an archived space: %v", err)
	}
}

func TestTheSystemWriterCountsTowardTheQuota(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "all", bills(access.ScopeAll))
	col := w.collectionID(at, "all")
	q := quota.New(w.db, quota.Limits{Workspace: 10}, nil)
	w.svc.WithQuota(q)
	if err := w.system(func(sw *SystemWriter) error {
		_, err := sw.Create(ctx, col, map[string]any{"number": "over"}, System{Integration: 1, Action: "x"})
		return err
	}); !errors.Is(err, quota.ErrExceeded) {
		t.Fatalf("a system create over the quota: %v", err)
	}
	var missing sql.NullInt64
	if err := w.db.QueryRow(`SELECT max(id) FROM records`).Scan(&missing); err != nil || missing.Valid {
		t.Fatalf("a refused system create left a record: %v", missing)
	}
}
