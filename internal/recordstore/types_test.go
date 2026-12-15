package recordstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

const photo = "0123456789abcdef0123456789abcdef"

func appFields() Declaration {
	return decl(access.ScopeAll, map[string]Field{
		"title":      {Type: String, Required: true},
		"kind":       {Type: String, Options: []string{"a", "b"}},
		"at":         {Type: Time},
		"photos":     {Type: Attachment, Max: num(2)},
		"where":      {Type: Location},
		"signed":     {Type: Signature},
		"created_at": {Type: String},
	})
}

func TestTheAppsTypesAndTheirValues(t *testing.T) {
	where := map[string]any{"lat": 1.5, "lon": -2.0, "accuracy_m": 10.0, "captured_at": "2026-01-02T10:00:00.000Z", "source": "device"}
	cases := []struct {
		f    Field
		good []any
		bad  []any
	}{
		{Field{Type: Time}, []any{"00:00", "23:59"}, []any{"24:00", "9:30", "09:60", 930}},
		{Field{Type: String, Options: []string{"a", "b"}}, []any{"a", "b"}, []any{"c", "", 1}},
		{Field{Type: Attachment, Max: num(2)}, []any{[]any{photo}, []any{photo, strings.Replace(photo, "0", "f", 1)}},
			[]any{[]any{}, []any{photo, photo}, []any{"x"}, photo, []any{photo, strings.Replace(photo, "0", "f", 1), strings.Replace(photo, "1", "f", 1)}}},
		{Field{Type: Signature}, []any{photo}, []any{"x", []any{photo}}},
		{Field{Type: Location}, []any{where, map[string]any{"lat": 0.0, "lon": 0.0, "captured_at": "2026-01-02T10:00:00+02:00", "source": "manual"}},
			[]any{map[string]any{"lat": 91.0, "lon": 0.0, "captured_at": "2026-01-02T10:00:00Z", "source": "manual"},
				map[string]any{"lat": 0.0, "lon": 0.0, "captured_at": "2026-01-02T10:00:00Z", "source": "gps"},
				map[string]any{"lat": 0.0, "lon": 0.0, "captured_at": "yesterday", "source": "manual"},
				map[string]any{"lat": 0.0, "lon": 0.0, "captured_at": "2026-01-02T10:00:00Z", "source": "manual", "extra": 1.0},
				map[string]any{"lat": 0.0, "lon": 0.0, "accuracy_m": -1.0, "captured_at": "2026-01-02T10:00:00Z", "source": "manual"},
				"here"}},
	}
	for _, tc := range cases {
		for _, v := range tc.good {
			if err := tc.f.CheckValue(v); err != nil {
				t.Errorf("%s %v: refused", tc.f.Type, v)
			}
		}
		for _, v := range tc.bad {
			if err := tc.f.CheckValue(v); err == nil {
				t.Errorf("%s %v: accepted", tc.f.Type, v)
			}
		}
	}
	for name, f := range map[string]Field{
		"no options":          {Type: String, Options: []string{}},
		"a repeated one":      {Type: String, Options: []string{"a", "a"}},
		"an empty one":        {Type: String, Options: []string{""}},
		"options of a number": {Type: Number, Options: []string{"1"}},
		"a default photo":     {Type: Signature, Default: json.RawMessage(`"` + photo + `"`)},
		"a list of photos":    {Type: List, Items: &Field{Type: Attachment}},
		"a hidden place":      {Type: Location, WriteOnly: true},
	} {
		if err := decl(access.ScopeAll, map[string]Field{"x": f}).checkIn(true); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheAppsTypesBelongToAnAppAndItsTrustedWriters(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	space, app := w.at(w.shared, 0), w.at(w.shared, w.openApp)
	var e *Error
	if _, err := w.svc.Declare(ctx, w.alice, space, "rows", appFields()); !errors.As(err, &e) || e.Reason != ReservedName {
		t.Fatalf("an app's field names in a space's collection: %v", err)
	}
	if _, err := w.svc.Declare(ctx, w.alice, space, "rows", without(appFields(), "created_at")); !errors.As(err, &e) || e.Reason != AppOnly {
		t.Fatalf("an app's types in a space's collection: %v", err)
	}
	w.collection(w.alice, app, "rows", appFields())
	records := w.svc.Records()
	r := w.add(w.alice, app, "rows", map[string]any{"title": "T", "kind": "a", "at": "09:30", "created_at": "old"})
	if _, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaApp}, app, "rows", map[string]any{"title": "T", "kind": "c"}, ""); !errors.As(err, &e) || e.Reason != BadValue {
		t.Fatalf("a value outside the options: %v", err)
	}
	for _, name := range []string{"photos", "where", "signed"} {
		value := map[string]any{"photos": []any{photo}, "signed": photo,
			"where": map[string]any{"lat": 0, "lon": 0, "captured_at": "2026-01-02T10:00:00Z", "source": "manual"}}[name]
		if _, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaApp}, app, "rows", map[string]any{"title": "T", name: value}, ""); !errors.As(err, &e) || e.Reason != ManagedField {
			t.Errorf("a create naming %s: %v", name, err)
		}
		if _, err := records.Update(ctx, Actor{ID: w.alice, Via: ViaApp}, app, "rows", r.ID, 1, map[string]any{name: nil}); !errors.As(err, &e) || e.Reason != ManagedField {
			t.Errorf("an update clearing %s: %v", name, err)
		}
		if _, err := w.list(w.alice, app, "rows", Query{Filters: []Filter{{Field: name, Op: "exists", Value: true}}}); !errors.As(err, &e) || e.Reason != BadFilter {
			t.Errorf("a filter on %s: %v", name, err)
		}
		if _, err := w.list(w.alice, app, "rows", Query{Sort: name}); !errors.As(err, &e) || e.Reason != BadSort {
			t.Errorf("a sort by %s: %v", name, err)
		}
	}
	if _, err := w.svc.Import(ctx, Actor{ID: w.alice, Via: ViaAPI}, app, []Exported{{Name: "imported", Declaration: appFields(),
		Records: []Record{{Data: map[string]any{"title": "T", "signed": photo}}}}}); !errors.As(err, &e) || e.Reason != ManagedField {
		t.Fatalf("an import of an app's photo: %v", err)
	}
	var made Record
	if err := w.system(func(sw *SystemWriter) (err error) {
		made, err = sw.Create(ctx, w.collectionID(app, "rows"), map[string]any{"title": "S", "photos": []any{photo}, "signed": photo}, System{Integration: 1, Action: "x"})
		return err
	}); err != nil || made.Data["signed"] != photo {
		t.Fatalf("the trusted writer's create: %+v, %v", made, err)
	}
	p, err := w.list(w.alice, app, "rows", Query{Sort: "created_at", Filters: []Filter{{Field: "created_at", Op: "=", Value: "old"}}})
	if err != nil || p.Count != 1 || p.Records[0].ID != r.ID {
		t.Fatalf("a field named created_at filters, and the sort stays the record's time: %+v, %v", p, err)
	}
	if p, err = w.list(w.alice, app, "rows", Query{Filters: []Filter{{Field: "at", Op: "<", Value: "10:00"}}}); err != nil || p.Count != 1 {
		t.Fatalf("a filter on a time: %+v, %v", p, err)
	}
	narrowed := appFields()
	kind := narrowed.Fields["kind"]
	kind.Options = []string{"a"}
	narrowed.Fields["kind"] = kind
	if _, err := w.svc.Change(ctx, w.alice, app, "rows", 1, narrowed); !errors.As(err, &e) || e.Reason != NarrowerLimit {
		t.Fatalf("an option removed from a collection with rows: %v", err)
	}
	wider := appFields()
	kind.Options = []string{"a", "b", "c"}
	wider.Fields["kind"] = kind
	if _, err := w.svc.Change(ctx, w.alice, app, "rows", 1, wider); err != nil {
		t.Fatalf("an option added: %v", err)
	}
}
