package recordstore

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func withPin(scope access.Scope) Declaration {
	return plus(bills(scope), "pin", Field{Type: String, WriteOnly: true})
}

func TestAWriteOnlyFieldIsHiddenFromItsCreator(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "cards", withPin(access.ScopeAll))
	records := w.svc.Records()
	r := w.add(w.alice, at, "cards", map[string]any{"number": "A", "pin": "1234"})
	if _, shown := r.Data["pin"]; shown {
		t.Fatalf("the create's reply carries the write-only field: %+v", r.Data)
	}
	got, err := records.Get(ctx, w.alice, at, "cards", r.ID)
	if _, shown := got.Data["pin"]; err != nil || shown {
		t.Fatalf("the creator's get: %+v, %v", got.Data, err)
	}
	p, err := w.list(w.alice, at, "cards", Query{})
	if _, shown := p.Records[0].Data["pin"]; err != nil || shown {
		t.Fatalf("the creator's list: %+v, %v", p, err)
	}
	for _, q := range []Query{
		{Filters: []Filter{{Field: "pin", Op: "=", Value: "1234"}}},
		{Filters: []Filter{{Field: "pin", Op: "exists", Value: true}}},
		{Sort: "pin"},
	} {
		_, err := w.list(w.alice, at, "cards", q)
		wantReason(t, err, "pin", WriteOnlyField)
	}
	up, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "cards", r.ID, 1, map[string]any{"total": 2})
	if _, shown := up.Data["pin"]; err != nil || shown {
		t.Fatalf("the update's reply: %+v, %v", up.Data, err)
	}
	_, err = records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, at, "cards", r.ID, 1, map[string]any{"total": 3})
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("a stale update: %v", err)
	}
	if _, shown := conflict.Current.Data["pin"]; shown {
		t.Fatal("a conflict's current row carries the write-only field")
	}
	h, err := records.History(ctx, w.alice, at, "cards", r.ID)
	if err != nil || len(h) != 2 {
		t.Fatalf("history: %+v, %v", h, err)
	}
	for _, e := range h {
		if _, shown := e.Data["pin"]; shown {
			t.Fatalf("a history entry carries the write-only field: %+v", e)
		}
	}
	managed, err := records.Get(ctx, w.admin, at, "cards", r.ID)
	if err != nil || managed.Data["pin"] != "1234" {
		t.Fatalf("a manager of the space: %+v, %v", managed.Data, err)
	}
	if p, err := w.list(w.admin, at, "cards", Query{Filters: []Filter{{Field: "pin", Op: "=", Value: "1234"}}, Sort: "pin"}); err != nil || p.Count != 1 {
		t.Fatalf("a manager's filter: %+v, %v", p, err)
	}
	if h, err := records.History(ctx, w.admin, at, "cards", r.ID); err != nil || h[0].Data["pin"] != "1234" {
		t.Fatalf("a manager's history: %+v, %v", h, err)
	}
}

func TestWhoReadsAWriteOnlyField(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	appAt, private := w.at(w.shared, w.rolesApp), w.at(w.alicePrivate, 0)
	w.collection(w.erin, appAt, "cards", withPin(access.ScopeAll))
	w.collection(w.alice, private, "cards", withPin(access.ScopeAll))
	appRow := w.add(w.alice, appAt, "cards", map[string]any{"number": "A", "pin": "1"})
	privateRow := w.add(w.alice, private, "cards", map[string]any{"number": "P", "pin": "2"})
	cases := []struct {
		name  string
		who   int64
		at    Place
		id    int64
		shown bool
	}{
		{"an app user, its creator", w.alice, appAt, appRow.ID, false},
		{"the app's data_manager", w.carol, appAt, appRow.ID, true},
		{"a private space's owner", w.alice, private, privateRow.ID, true},
	}
	for _, tc := range cases {
		r, err := w.svc.Records().Get(ctx, tc.who, tc.at, "cards", tc.id)
		if _, shown := r.Data["pin"]; err != nil || shown != tc.shown {
			t.Errorf("%s: %+v, %v; want shown %v", tc.name, r.Data, err, tc.shown)
		}
		for _, q := range []Query{{Filters: []Filter{{Field: "pin", Op: "exists", Value: true}}}, {Sort: "pin"}} {
			p, err := w.list(tc.who, tc.at, "cards", q)
			if !tc.shown {
				wantReason(t, err, "pin", WriteOnlyField)
			} else if err != nil || p.Count != 1 {
				t.Errorf("%s: %+v by the write-only field: %+v, %v", tc.name, q, p, err)
			}
		}
	}
}
