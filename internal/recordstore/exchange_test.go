package recordstore

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func dataOf(cols []Exported) string {
	out := ""
	for _, c := range cols {
		out += fmt.Sprintf("%s/%d:", c.Name, c.AppID)
		for _, r := range c.Records {
			out += fmt.Sprint(r.Data)
		}
		out += ";"
	}
	return out
}

func TestAnExportImportRoundTrip(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	private, shared := w.at(w.alicePrivate, 0), w.at(w.shared, 0)
	w.collection(w.alice, private, "invoices", withPin(access.ScopeOwn))
	w.collection(w.alice, private, "notes", bills(access.ScopeAll))
	w.add(w.alice, private, "invoices", map[string]any{"number": "A-1", "total": 12.5, "pin": "1234", "tags": []any{"x", "y"}})
	w.add(w.alice, private, "invoices", map[string]any{"number": "A-2", "issued": "2026-02-03"})
	w.add(w.alice, private, "notes", map[string]any{"number": "N-1"})
	out, err := w.svc.Export(ctx, w.alice, private.Space)
	if err != nil || len(out) != 2 || len(out[0].Records) != 2 || out[0].Records[0].Data["pin"] != "1234" {
		t.Fatalf("the owner's export: %+v, %v", out, err)
	}
	if _, err := w.svc.Import(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, out); err != nil {
		t.Fatal(err)
	}
	if n := w.scalar(`SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id
		WHERE c.space_id = ? AND json_extract(r.data, '$.pin') = '1234'`, w.shared); n != 1 {
		t.Fatalf("the write-only value was not imported: %d", n)
	}
	delete(out[0].Records[0].Data, "pin")
	back, err := w.svc.Export(ctx, w.alice, shared.Space)
	if err != nil {
		t.Fatal(err)
	}
	if dataOf(back) != dataOf(out) {
		t.Fatalf("after the round trip:\n%s\nwant\n%s", dataOf(back), dataOf(out))
	}
	for _, c := range back {
		for _, r := range c.Records {
			if r.CreatedBy == nil || *r.CreatedBy != w.alice {
				t.Fatalf("an imported record's creator: %+v", r)
			}
		}
	}
	if n := w.scalar(`SELECT count(*) FROM record_history h JOIN record_collections c ON c.id = h.collection_id
		WHERE c.space_id = ? AND h.op = 'create' AND h.via = 'api'`, w.shared); n != 3 {
		t.Fatalf("imported history rows = %d", n)
	}
	if managed, err := w.svc.Export(ctx, w.admin, shared.Space); err != nil || len(managed[0].Records) != 0 || len(managed[1].Records) != 1 {
		t.Fatalf("a manager's export of another's rows of an own collection: %+v, %v", managed, err)
	}
	w.add(w.carol, shared, "invoices", map[string]any{"number": "C-1"})
	if mine, _ := w.svc.Export(ctx, w.alice, shared.Space); len(mine[0].Records) != 2 {
		t.Fatalf("an editor's export of an own collection carries another's row: %+v", mine[0].Records)
	}
}

func TestAnImportIsAllOrNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared := w.at(w.shared, 0)
	w.collection(w.alice, shared, "taken", bills(access.ScopeAll))
	good := Exported{Name: "fresh", Declaration: bills(access.ScopeAll), Records: []Record{{Data: map[string]any{"number": "1"}}}}
	cases := []struct {
		name string
		who  int64
		at   Place
		cols []Exported
		want error
	}{
		{"a name already there", w.alice, shared, []Exported{good, {Name: "taken", Declaration: bills(access.ScopeAll)}}, ErrExists},
		{"a viewer", w.bob, shared, []Exported{good}, ErrForbidden},
		{"another member's private space", w.bob, w.at(w.alicePrivate, 0), []Exported{good}, access.ErrNotFound},
		{"an app the caller doesn't build", w.alice, w.at(w.shared, w.rolesApp), []Exported{good}, ErrForbidden},
	}
	for _, tc := range cases {
		if _, err := w.svc.Import(ctx, Actor{ID: tc.who, Via: ViaAPI}, tc.at, tc.cols); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v; want %v", tc.name, err, tc.want)
		}
	}
	bad := good
	bad.Records = append([]Record{{Data: map[string]any{"number": "2"}}}, Record{Data: map[string]any{"total": "x"}})
	if _, err := w.svc.Import(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, []Exported{bad}); err == nil {
		t.Fatal("an import with an invalid record was accepted")
	}
	if n := w.scalar(`SELECT count(*) FROM record_collections WHERE NOT (app_id IS NOT NULL AND name = 'records')`); n != 1 {
		t.Fatalf("collections after the refused imports = %d", n)
	}
	if n := w.scalar(`SELECT count(*) FROM records`); n != 0 {
		t.Fatalf("records after the refused imports = %d", n)
	}
}

func TestAnExportShowsOnlyWhatTheCallerReads(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	appAt, private := w.at(w.shared, w.rolesApp), w.at(w.alicePrivate, 0)
	w.collection(w.erin, appAt, "answers", bills(access.ScopeAll))
	w.add(w.alice, appAt, "answers", map[string]any{"number": "A"})
	w.add(w.carol, appAt, "answers", map[string]any{"number": "C"})
	cases := []struct {
		who  int64
		want string
	}{
		{w.alice, fmt.Sprintf("answers/%d:map[number:A paid:false];", w.rolesApp)},
		{w.carol, fmt.Sprintf("answers/%d:map[number:A paid:false]map[number:C paid:false];", w.rolesApp)},
		{w.admin, ""},
		{w.erin, ""},
	}
	for _, tc := range cases {
		out, err := w.svc.Export(ctx, tc.who, appAt.Space)
		if err != nil || dataOf(out) != tc.want {
			t.Errorf("user %d: %s, %v; want %s", tc.who, dataOf(out), err, tc.want)
		}
	}
	for _, tc := range []struct {
		who int64
		sp  access.Space
	}{
		{w.bob, private.Space},
		{w.admin, private.Space},
		{w.mallory, appAt.Space},
		{w.stranger, appAt.Space},
		{w.alice, access.Space{ID: w.alicePrivate, WorkspaceID: w.ws, Generation: private.Space.Generation + 1}},
	} {
		if _, err := w.svc.Export(ctx, tc.who, tc.sp); !errors.Is(err, access.ErrNotFound) {
			t.Errorf("user %d, space %+v: %v", tc.who, tc.sp, err)
		}
	}
	if _, err := w.svc.Export(ctx, w.alice, private.Space); err != nil {
		t.Fatal(err)
	}
}

func TestAnImportRefusesARefTheCallerCannotRead(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared := w.at(w.shared, 0)
	w.collection(w.alice, shared, "people", bills(access.ScopeOwn))
	theirs := w.add(w.carol, shared, "people", map[string]any{"number": "C"})
	ours := w.add(w.alice, shared, "people", map[string]any{"number": "A"})
	tasks := func(owner any) []Exported {
		return []Exported{{Name: "tasks", Declaration: decl(access.ScopeAll, map[string]Field{"owner": {Type: Ref}}), Records: []Record{
			{Data: map[string]any{"owner": ours.ID}},
			{Data: map[string]any{"owner": owner}},
		}}}
	}
	for _, tc := range []struct {
		name  string
		owner any
	}{
		{"a missing record", 999999},
		{"a record the caller can't read", theirs.ID},
	} {
		_, err := w.svc.Import(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, tasks(tc.owner))
		wantReason(t, err, "owner", BadRef)
		if n := w.scalar(`SELECT count(*) FROM record_collections WHERE name = 'tasks'`); n != 0 {
			t.Fatalf("%s: a collection was left behind: %d", tc.name, n)
		}
		if n := w.scalar(`SELECT count(*) FROM records`); n != 2 {
			t.Fatalf("%s: records after the refused import = %d", tc.name, n)
		}
		if n := w.scalar(`SELECT count(*) FROM record_history`); n != 2 {
			t.Fatalf("%s: history rows after the refused import = %d", tc.name, n)
		}
	}
	if _, err := w.svc.Import(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, tasks(ours.ID)); err != nil {
		t.Fatalf("an import whose refs the caller reads: %v", err)
	}
}
