package recordstore

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

const sweepCutoff = "9999-01-01T00:00:00.000Z"

func (w *world) holdSpace(space, generationShift int64) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation)
		SELECT workspace_id, 'space', id, generation + ? FROM spaces WHERE id = ? RETURNING id`, generationShift, space)
}

func (w *world) releaseHold(id int64) {
	w.t.Helper()
	w.exec(`UPDATE legal_holds SET released_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'), released_by = ? WHERE id = ?`, w.admin, id)
}

func (w *world) deletedRecord(at Place, name, number string) int64 {
	w.t.Helper()
	r := w.add(w.alice, at, name, map[string]any{"number": number})
	if err := w.svc.Records().Delete(context.Background(), Actor{ID: w.alice, Via: ViaApp}, at, name, r.ID, 1); err != nil {
		w.t.Fatal(err)
	}
	return r.ID
}

func TestAHeldSpacesDeletedRecordsSurviveTheSweepAndAnotherSpacesGo(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	held := w.at(w.shared, 0)
	sibling := w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Sibling') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, sibling, w.alice)
	free := w.at(sibling, 0)
	w.collection(w.alice, held, "bills", bills(access.ScopeAll))
	w.collection(w.alice, free, "bills", bills(access.ScopeAll))
	keptID := w.deletedRecord(held, "bills", "held")
	goneID := w.deletedRecord(free, "bills", "free")
	hold := w.holdSpace(w.shared, 0)

	if n, err := CountDeletedBefore(ctx, w.db, cutBefore(sweepCutoff)); err != nil || n != 1 {
		t.Fatalf("the count includes held rows: %d, %v", n, err)
	}
	if n, err := PurgeDeleted(ctx, w.db, cutBefore(sweepCutoff), 10); err != nil || n != 1 {
		t.Fatalf("purged %d, %v", n, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ?`, keptID); n != 1 {
		t.Fatal("a held space's deleted record was removed")
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, keptID); n != 2 {
		t.Fatalf("a held record's history: %d", n)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ?`, goneID); n != 0 {
		t.Fatal("an unheld space's deleted record remains")
	}

	w.releaseHold(hold)
	if n, err := PurgeDeleted(ctx, w.db, cutBefore(sweepCutoff), 10); err != nil || n != 1 {
		t.Fatalf("after the release purged %d, %v", n, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ?`, keptID); n != 0 {
		t.Fatal("a released hold still protects the record")
	}
}

func TestAHoldOnAnEarlierGenerationProtectsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "bills", bills(access.ScopeAll))
	id := w.deletedRecord(at, "bills", "A")
	w.holdSpace(w.shared, -1)
	w.holdSpace(w.shared, 1)
	if n, err := PurgeDeleted(ctx, w.db, cutBefore(sweepCutoff), 10); err != nil || n != 1 {
		t.Fatalf("purged %d, %v", n, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ?`, id); n != 0 {
		t.Fatal("a hold of another generation kept the record")
	}
}

func TestAHeldRecordsHistoryIsNotCapped(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "all", bills(access.ScopeAll))
	by := Actor{ID: w.alice, Via: ViaApp}
	r := w.add(w.alice, at, "all", map[string]any{"number": "A"})
	w.exec(`UPDATE records SET version = ? WHERE id = ?`, MaxRevisions, r.ID)
	w.exec(`WITH RECURSIVE v(n) AS (SELECT 2 UNION ALL SELECT n + 1 FROM v WHERE n < ?)
		INSERT INTO record_history (record_id, collection_id, op, data, version, via)
		SELECT h.record_id, h.collection_id, 'update', h.data, v.n, h.via FROM record_history h, v WHERE h.record_id = ?`, MaxRevisions, r.ID)
	hold := w.holdSpace(w.shared, 0)
	if _, err := w.svc.Records().Update(ctx, by, at, "all", r.ID, MaxRevisions, map[string]any{"total": 1}); err != nil {
		t.Fatal(err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); n != MaxRevisions+1 {
		t.Fatalf("a held record's history was trimmed to %d", n)
	}
	w.releaseHold(hold)
	if _, err := w.svc.Records().Update(ctx, by, at, "all", r.ID, MaxRevisions+1, map[string]any{"total": 2}); err != nil {
		t.Fatal(err)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ?`, r.ID); n != MaxRevisions {
		t.Fatalf("after the release the history holds %d", n)
	}
}

func TestAFieldCantBeErasedInAHeldSpace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.declare(w.alice, at, "answers")
	w.add(w.alice, at, "answers", map[string]any{"question": "Why?", "score": 3})
	if _, err := w.svc.Change(ctx, w.alice, at, "answers", 1, without(answers(), "score")); err != nil {
		t.Fatal(err)
	}
	hold := w.holdSpace(w.shared, 0)
	_, err := w.svc.Erase(ctx, w.admin, at, "answers", 2, "score")
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeLegalHoldInForce || api.Status != http.StatusConflict {
		t.Fatalf("an erase in a held space: %v", err)
	}
	if w.erasures() != 0 {
		t.Fatal("a refused erasure was audited")
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE json_type(data, '$.score') IS NOT NULL`); n != 1 {
		t.Fatal("a refused erasure removed values")
	}
	if n := w.scalar(`SELECT version FROM record_collections WHERE name = 'answers'`); n != 2 {
		t.Fatalf("a refused erasure changed the collection to version %d", n)
	}

	w.releaseHold(hold)
	if c, err := w.svc.Erase(ctx, w.admin, at, "answers", 2, "score"); err != nil || c.Version != 3 {
		t.Fatalf("an erase after the release: %+v, %v", c, err)
	}
}
