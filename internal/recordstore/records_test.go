package recordstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordaccess"
)

func bills(scope access.Scope) Declaration {
	return decl(scope, map[string]Field{
		"number": {Type: String, Required: true, Max: num(64)},
		"total":  {Type: Number, Min: num(0)},
		"paid":   {Type: Boolean, Default: json.RawMessage(`false`)},
		"issued": {Type: Date},
		"tags":   {Type: List, Items: &Field{Type: String}},
	})
}

func (w *world) collection(who int64, at Place, name string, d Declaration) {
	w.t.Helper()
	if _, err := w.svc.Declare(context.Background(), who, at, name, d); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) add(who int64, at Place, name string, fields map[string]any) Record {
	w.t.Helper()
	r, err := w.svc.Records().Create(context.Background(), Actor{ID: who, Via: ViaAPI}, at, name, fields, "")
	if err != nil {
		w.t.Fatalf("create by %d: %v", who, err)
	}
	return r
}

func (w *world) list(who int64, at Place, name string, q Query) (Page, error) {
	return w.svc.Records().List(context.Background(), who, at, name, q)
}

func numbers(p Page) []string {
	out := []string{}
	for _, r := range p.Records {
		out = append(out, fmt.Sprint(r.Data["number"]))
	}
	return out
}

func TestACreateStoresTheCallerTheDefaultsAndAHistoryRow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	r := w.add(w.alice, at, "invoices", map[string]any{"number": "A-1", "total": 12.5, "tags": []string{"x"}})
	if r.CreatedBy == nil || *r.CreatedBy != w.alice || r.Version != 1 || r.Data["paid"] != false {
		t.Fatalf("created: %+v", r)
	}
	if fmt.Sprint(r.Data["total"]) != "12.5" {
		t.Fatalf("total: %#v", r.Data["total"])
	}
	var op, via, data string
	var actor, creator int64
	if err := w.db.QueryRow(`SELECT op, via, data, actor, created_by FROM record_history WHERE record_id = ?`, r.ID).
		Scan(&op, &via, &data, &actor, &creator); err != nil {
		t.Fatal(err)
	}
	if op != "create" || via != "api" || actor != w.alice || creator != w.alice || data != `{"number":"A-1","paid":false,"tags":["x"],"total":12.5}` {
		t.Fatalf("history: %s %s %s by %d, creator %d", op, via, data, actor, creator)
	}
	records := w.svc.Records()
	for _, tc := range []struct {
		fields map[string]any
		want   Reason
	}{
		{map[string]any{"total": 1}, MissingField},
		{map[string]any{"number": "A-2", "secret": 1}, UnknownField},
		{map[string]any{"number": "A-2", "total": -1}, BadValue},
		{map[string]any{"number": 7}, BadValue},
		{map[string]any{"number": "A-2", "issued": "2026-13-01"}, BadValue},
	} {
		_, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", tc.fields, "")
		var e *Error
		if !errors.As(err, &e) || e.Reason != tc.want {
			t.Errorf("create %v: %v; want %s", tc.fields, err, tc.want)
		}
	}
	if _, err := records.Create(ctx, Actor{ID: w.alice, Via: "browser"}, at, "invoices", map[string]any{"number": "A-2"}, ""); err == nil {
		t.Error("an unknown via was accepted")
	}
	w.svc.SetLimits(Limits{RecordBytes: 40})
	_, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "A-very-long-number-0000000000"}, "")
	wantReason(t, err, "", RecordTooLarge)
	if n := w.scalar(`SELECT count(*) FROM records`); n != 1 {
		t.Fatalf("records = %d; want only the first", n)
	}
}

func TestARetriedCreateIsOneRow(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	records := w.svc.Records()
	first, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaRoutine}, at, "invoices", map[string]any{"number": "A-1"}, "run-7")
	if err != nil {
		t.Fatal(err)
	}
	again, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaRoutine}, at, "invoices", map[string]any{"number": "A-1"}, "run-7")
	if err != nil || again.ID != first.ID {
		t.Fatalf("the retry: %+v, %v; want row %d", again, err, first.ID)
	}
	theirs, err := records.Create(ctx, Actor{ID: w.carol, Via: ViaAgent}, at, "invoices", map[string]any{"number": "C-1"}, "run-7")
	if err != nil || theirs.ID == first.ID || theirs.Data["number"] != "C-1" {
		t.Fatalf("another person's create with the same key: %+v, %v", theirs, err)
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 2 {
		t.Fatalf("records = %d; want 2", n)
	}
	if n := w.scalar(`SELECT count(*) FROM record_history`); n != 2 {
		t.Fatalf("history rows = %d; want 2", n)
	}
}

func TestTheSpaceAloneTable(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared, private := w.at(w.shared, 0), w.at(w.alicePrivate, 0)
	w.collection(w.alice, shared, "all", bills(access.ScopeAll))
	w.collection(w.alice, shared, "own", bills(access.ScopeOwn))
	w.collection(w.alice, private, "own", bills(access.ScopeOwn))
	for _, name := range []string{"all", "own"} {
		w.add(w.alice, shared, name, map[string]any{"number": "A"})
		w.add(w.carol, shared, name, map[string]any{"number": "C"})
	}
	w.add(w.alice, private, "own", map[string]any{"number": "P"})
	cases := []struct {
		who   int64
		at    Place
		name  string
		want  []string
		scope access.Scope
		err   error
	}{
		{w.alice, private, "own", []string{"P"}, access.ScopeAll, nil},
		{w.alice, shared, "all", []string{"A", "C"}, access.ScopeAll, nil},
		{w.alice, shared, "own", []string{"A"}, access.ScopeOwn, nil},
		{w.bob, shared, "all", []string{"A", "C"}, access.ScopeAll, nil},
		{w.bob, shared, "own", nil, "", recordaccess.ErrForbidden},
		{w.mallory, shared, "all", nil, "", access.ErrNotFound},
		{w.bob, private, "own", nil, "", access.ErrNotFound},
		{w.admin, private, "own", nil, "", access.ErrNotFound},
		{w.stranger, shared, "all", nil, "", access.ErrNotFound},
	}
	for _, tc := range cases {
		p, err := w.list(tc.who, tc.at, tc.name, Query{})
		if !errors.Is(err, tc.err) {
			t.Errorf("user %d, %s: %v; want %v", tc.who, tc.name, err, tc.err)
			continue
		}
		if err == nil && (fmt.Sprint(numbers(p)) != fmt.Sprint(tc.want) || p.Scope != tc.scope || p.Count != int64(len(tc.want))) {
			t.Errorf("user %d, %s: %v count %d scope %s; want %v %s", tc.who, tc.name, numbers(p), p.Count, p.Scope, tc.want, tc.scope)
		}
	}
	if _, err := w.svc.Records().Create(ctx, Actor{ID: w.bob, Via: ViaAPI}, shared, "all", map[string]any{"number": "B"}, ""); !errors.Is(err, recordaccess.ErrForbidden) {
		t.Fatalf("a viewer created: %v", err)
	}
	archived := w.at(w.archived, 0)
	w.exec(`UPDATE spaces SET archived_at = NULL WHERE id = ?`, w.archived)
	w.collection(w.admin, archived, "all", bills(access.ScopeAll))
	w.add(w.admin, archived, "all", map[string]any{"number": "O"})
	w.exec(`UPDATE spaces SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.archived)
	if p, err := w.list(w.admin, archived, "all", Query{}); err != nil || p.Count != 1 {
		t.Fatalf("an archived space reads: %+v, %v", p, err)
	}
	if _, err := w.svc.Records().Create(ctx, Actor{ID: w.admin, Via: ViaAPI}, archived, "all", map[string]any{"number": "N"}, ""); !errors.Is(err, recordaccess.ErrForbidden) {
		t.Fatalf("a create in an archived space: %v", err)
	}
	carols := w.scalar(`SELECT id FROM records WHERE created_by = ? AND collection_id = (SELECT id FROM record_collections WHERE name = 'own' AND space_id = ?)`, w.carol, w.shared)
	if _, err := w.svc.Records().Get(ctx, w.alice, shared, "own", carols); !errors.Is(err, ErrRecordNotFound) {
		t.Fatalf("an editor got another's row of an own collection: %v", err)
	}
	if r, err := w.svc.Records().Get(ctx, w.carol, shared, "own", carols); err != nil || r.Data["number"] != "C" {
		t.Fatalf("its creator: %+v, %v", r, err)
	}
}

func TestTheAppRoleTable(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, w.rolesApp)
	w.grant(w.rolesApp, w.bob, access.AppReader)
	w.collection(w.erin, at, "all", bills(access.ScopeAll))
	w.collection(w.erin, at, "own", bills(access.ScopeOwn))
	for _, name := range []string{"all", "own"} {
		w.add(w.alice, at, name, map[string]any{"number": "A"})
		w.add(w.carol, at, name, map[string]any{"number": "C"})
	}
	cases := []struct {
		who   int64
		name  string
		want  []string
		scope access.Scope
		err   error
	}{
		{w.bob, "all", []string{"A", "C"}, access.ScopeAll, nil},
		{w.bob, "own", []string{}, access.ScopeOwn, nil},
		{w.alice, "all", []string{"A"}, access.ScopeOwn, nil},
		{w.alice, "own", []string{"A"}, access.ScopeOwn, nil},
		{w.carol, "all", []string{"A", "C"}, access.ScopeAll, nil},
		{w.carol, "own", []string{"C"}, access.ScopeOwn, nil},
		{w.erin, "all", nil, "", recordaccess.ErrForbidden},
		{w.admin, "all", nil, "", access.ErrAppNotFound},
	}
	for _, tc := range cases {
		p, err := w.list(tc.who, at, tc.name, Query{})
		if !errors.Is(err, tc.err) {
			t.Errorf("user %d, %s: %v; want %v", tc.who, tc.name, err, tc.err)
			continue
		}
		if err == nil && (fmt.Sprint(numbers(p)) != fmt.Sprint(tc.want) || p.Scope != tc.scope || p.Count != int64(len(tc.want))) {
			t.Errorf("user %d, %s: %v count %d scope %s; want %v %s", tc.who, tc.name, numbers(p), p.Count, p.Scope, tc.want, tc.scope)
		}
	}
	for _, who := range []int64{w.bob, w.erin} {
		if _, err := w.svc.Records().Create(ctx, Actor{ID: who, Via: ViaApp}, at, "all", map[string]any{"number": "X"}, ""); !errors.Is(err, recordaccess.ErrForbidden) {
			t.Errorf("user %d without submit created: %v", who, err)
		}
	}
}

func TestACountShowsOnlyTheCallersRows(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "own", bills(access.ScopeOwn))
	for i := range 5 {
		w.add(w.carol, at, "own", map[string]any{"number": fmt.Sprint("C", i)})
	}
	w.add(w.alice, at, "own", map[string]any{"number": "A"})
	p, err := w.list(w.alice, at, "own", Query{Limit: 1})
	if err != nil || p.Count != 1 || len(p.Records) != 1 || p.Next != "" {
		t.Fatalf("alice's page: %+v, %v", p, err)
	}
	p, err = w.list(w.alice, at, "own", Query{Filters: []Filter{{Field: "number", Op: "=", Value: "C0"}}})
	if err != nil || p.Count != 0 {
		t.Fatalf("a filter for another's value: %+v, %v", p, err)
	}
}

func TestFiltersAndSortsNameDeclaredFieldsOnly(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	added := w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 5})
	if _, err := w.svc.Change(ctx, w.alice, at, "invoices", 1, without(bills(access.ScopeAll), "total")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []Query{
		{Filters: []Filter{{Field: "secret", Op: "=", Value: "x"}}},
		{Filters: []Filter{{Field: "total", Op: ">", Value: 1}}},
		{Sort: "total"},
		{Sort: "secret"},
		{Filters: []Filter{{Field: "number", Op: "like", Value: "A"}}},
		{Filters: []Filter{{Field: "number", Op: "=", Value: 1}}},
		{Filters: []Filter{{Field: "tags", Op: "=", Value: "x"}}},
		{Sort: "tags"},
		{Cursor: "not a cursor"},
	} {
		p, err := w.list(w.alice, at, "invoices", q)
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("query %+v: %+v, %v; want a refusal", q, p, err)
		}
	}
	r, err := w.svc.Records().Get(ctx, w.alice, at, "invoices", added.ID)
	if err != nil || r.Data["total"] != nil || r.Data["number"] != "A" {
		t.Fatalf("a removed field is returned: %+v, %v", r, err)
	}
}

func TestFiltersBindTheirValues(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	w.add(w.alice, at, "invoices", map[string]any{"number": "A", "total": 5, "paid": true, "issued": "2026-01-02"})
	w.add(w.alice, at, "invoices", map[string]any{"number": "B", "total": 15, "issued": "2026-03-04"})
	w.add(w.alice, at, "invoices", map[string]any{"number": "x' OR 1=1 --"})
	cases := []struct {
		f    Filter
		want []string
	}{
		{Filter{"number", "=", "x' OR 1=1 --"}, []string{"x' OR 1=1 --"}},
		{Filter{"number", "=", "' OR 1=1 --"}, []string{}},
		{Filter{"total", ">=", 5}, []string{"A", "B"}},
		{Filter{"total", "<", json.Number("10")}, []string{"A"}},
		{Filter{"total", "!=", 5}, []string{"B"}},
		{Filter{"paid", "=", true}, []string{"A"}},
		{Filter{"paid", "=", false}, []string{"B", "x' OR 1=1 --"}},
		{Filter{"issued", ">", "2026-02-01"}, []string{"B"}},
		{Filter{"number", "in", []string{"A", "B"}}, []string{"A", "B"}},
		{Filter{"total", "exists", false}, []string{"x' OR 1=1 --"}},
	}
	for _, tc := range cases {
		p, err := w.list(w.alice, at, "invoices", Query{Filters: []Filter{tc.f}})
		if err != nil || fmt.Sprint(numbers(p)) != fmt.Sprint(tc.want) || p.Count != int64(len(tc.want)) {
			t.Errorf("filter %+v: %v (%d), %v; want %v", tc.f, numbers(p), p.Count, err, tc.want)
		}
	}
}

func TestACursorPagesBySortValueAndID(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	totals := []any{3, nil, 1, 3, 2, nil, 1}
	for i, total := range totals {
		fields := map[string]any{"number": fmt.Sprint(i)}
		if total != nil {
			fields["total"] = total
		}
		w.add(w.alice, at, "invoices", fields)
	}
	for _, tc := range []struct {
		q    Query
		want string
	}{
		{Query{Sort: "total"}, "[2 6 4 0 3 1 5]"},
		{Query{Sort: "total", Desc: true}, "[3 0 4 6 2 5 1]"},
		{Query{}, "[0 1 2 3 4 5 6]"},
		{Query{Sort: "id", Desc: true}, "[6 5 4 3 2 1 0]"},
		{Query{Sort: "number", Filters: []Filter{{"total", ">", 1}}}, "[0 3 4]"},
	} {
		for _, size := range []int{1, 2, 3, 100} {
			q := tc.q
			q.Limit = size
			var got []string
			for range 10 {
				p, err := w.list(w.alice, at, "invoices", q)
				if err != nil {
					t.Fatalf("%+v: %v", q, err)
				}
				got = append(got, numbers(p)...)
				if p.Next == "" {
					break
				}
				q.Cursor = p.Next
			}
			if fmt.Sprint(got) != tc.want {
				t.Errorf("%+v by %d: %v; want %s", tc.q, size, got, tc.want)
			}
		}
	}
	p, err := w.list(w.alice, at, "invoices", Query{Sort: "total", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.list(w.alice, at, "invoices", Query{Sort: "number", Cursor: p.Next}); err == nil {
		t.Fatal("a cursor of another sort was accepted")
	}
	w.svc.SetLimits(Limits{PageSize: 3})
	if p, err := w.list(w.alice, at, "invoices", Query{Limit: 50}); err != nil || len(p.Records) != 3 || p.Count != 7 {
		t.Fatalf("the page size setting: %d records of %d, %v", len(p.Records), p.Count, err)
	}
}
