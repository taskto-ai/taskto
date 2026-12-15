package recordstore

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestAnErasureRemovesTheValuesFromEveryRow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	other := w.at(w.shared, w.openApp)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	w.collection(w.alice, other, "invoices", bills(access.ScopeAll))
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 12})
	kept := w.add(w.alice, other, "invoices", map[string]any{"number": "K", "total": 7})
	if _, err := w.svc.Change(ctx, w.alice, at, "invoices", 1, without(bills(access.ScopeAll), "total")); err != nil {
		t.Fatal(err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE json_extract(data, '$.total') = 12`); n != 1 {
		t.Fatalf("a removed field's value is gone before its erasure: %d", n)
	}
	if _, err := w.svc.Erase(ctx, w.admin, at, "invoices", 2, "total"); err != nil {
		t.Fatal(err)
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ? AND json_type(data, '$.total') IS NOT NULL`, r.ID); n != 0 {
		t.Fatal("the record keeps the erased value")
	}
	if n := w.scalar(`SELECT count(*) FROM record_history WHERE record_id = ? AND json_type(data, '$.total') IS NOT NULL`, r.ID); n != 0 {
		t.Fatal("the history keeps the erased value")
	}
	if n := w.scalar(`SELECT count(*) FROM records WHERE id = ? AND json_extract(data, '$.total') = 7`, kept.ID); n != 1 {
		t.Fatal("an erasure reached another collection's rows")
	}
	if _, err := w.svc.Change(ctx, w.alice, at, "invoices", 3, plus(bills(access.ScopeAll), "total", Field{Type: String})); err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.Records().Get(ctx, w.alice, at, "invoices", r.ID)
	if err != nil || got.Data["total"] != nil || got.Data["number"] != "A" {
		t.Fatalf("after the field came back as text: %+v, %v", got, err)
	}
}
