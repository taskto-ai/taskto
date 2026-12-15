package apps

import (
	"context"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/recordstore"
)

func TestEveryAppFieldTypeHasAStoreDeclarationThatTakesItsValues(t *testing.T) {
	def, err := captureDefinition(t, `[
		{"name": "title", "type": "string", "required": true, "max_length": 20},
		{"name": "note", "type": "string"},
		{"name": "amount", "type": "number", "min": 0.5, "max": 99.5},
		{"name": "done", "type": "boolean"},
		{"name": "day", "type": "date"},
		{"name": "hour", "type": "time"},
		{"name": "kind", "type": "choice", "options": ["a", "b"], "option_labels": {"a": "First"}},
		{"name": "photos", "type": "attachment", "max_files": 3},
		{"name": "place", "type": "location", "capture": "submit", "editable": true},
		{"name": "signed", "type": "signature"},
		{"name": "code", "type": "barcode", "format": "ean_13"},
		{"name": "created_at", "type": "string"}
	]`).Check()
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]any{
		"title": "Lunch", "note": "x", "amount": "12.25", "done": "true", "day": "2026-01-02", "hour": "09:30",
		"kind": []any{"a"}, "photos": []any{"0123456789abcdef0123456789abcdef"}, "signed": "0123456789abcdef0123456789abcdee",
		"place":      map[string]any{"lat": 1.5, "lon": 2.5, "accuracy_m": 3.0, "captured_at": "2026-01-02T10:00:00+01:00", "source": "device"},
		"code":       "4006381333931",
		"created_at": "old",
	}
	d := def.Collection.Declaration()
	if len(d.Fields) != len(def.Collection.Fields) {
		t.Fatalf("declared %d fields of %d", len(d.Fields), len(def.Collection.Fields))
	}
	row := map[string]any{}
	for _, f := range def.Collection.Fields {
		value, present, err := f.parse(inputs[f.Name])
		if err != nil || !present {
			t.Fatalf("%s: the app refused its own sample: %v", f.Name, err)
		}
		if err := d.Fields[f.Name].CheckValue(value); err != nil {
			t.Errorf("%s (%s): the store refuses %v, which the app stores", f.Name, f.Type, value)
		}
		row[f.Name] = value
	}
	if err := def.Collection.Fits(row); err != nil {
		t.Fatal(err)
	}
	want := map[string]recordstore.Type{"title": recordstore.String, "kind": recordstore.String, "code": recordstore.String,
		"hour": recordstore.Time, "photos": recordstore.Attachment, "place": recordstore.Location, "signed": recordstore.Signature}
	for name, typ := range want {
		if d.Fields[name].Type != typ {
			t.Errorf("%s is declared %s; want %s", name, d.Fields[name].Type, typ)
		}
	}
	if f := d.Fields["title"]; !f.Required || *f.Max != 20 || *d.Fields["note"].Max != DefaultMaxLength || *d.Fields["photos"].Max != 3 {
		t.Fatalf("limits: %+v", d.Fields)
	}
	if f := d.Fields["amount"]; *f.Min != 0.5 || *f.Max != 99.5 || fmt.Sprint(d.Fields["kind"].Options) != "[a b]" {
		t.Fatalf("number and choice: %+v %+v", f, d.Fields["kind"])
	}
	if d.Fields["kind"].CheckValue("c") == nil || d.Fields["title"].CheckValue("this title is far too long") == nil {
		t.Fatal("the declaration took a value outside the app's limits")
	}
}

func TestEveryBundledAppDeclaresInTheStore(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	store := recordstore.New(w.e.db, w.e.s.access)
	sp, err := w.e.s.access.Check(ctx, w.alice.id, w.shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	templates, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	defs := map[string]Definition{"example": example(t)}
	for _, tpl := range templates {
		defs[tpl.ID] = tpl.Definition
	}
	i := 0
	for name, def := range defs {
		i++
		checked, err := def.Check()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := store.Declare(ctx, w.alice.id, recordstore.Place{Space: sp, AppID: w.sharedApp.ID}, fmt.Sprintf("c%d", i), checked.Collection.Declaration()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestANumberBoundBeyondSafeIntegersStillMapsAndStaysTheApps(t *testing.T) {
	def, err := captureDefinition(t, `[
		{"name": "huge", "type": "number", "min": -1e300, "max": 1e300},
		{"name": "half", "type": "number", "min": 2, "max": 1e20}
	]`).Check()
	if err != nil {
		t.Fatal(err)
	}
	d := def.Collection.Declaration()
	if err := d.Check(); err != nil {
		t.Fatalf("an app with large bounds doesn't map: %v", err)
	}
	if f := d.Fields["huge"]; f.Min != nil || f.Max != nil {
		t.Fatalf("bounds beyond safe integers: %+v", f)
	}
	if f := d.Fields["half"]; f.Min == nil || *f.Min != 2 || f.Max != nil {
		t.Fatalf("a safe bound beside a large one: %+v", f)
	}
	if err := d.Fields["half"].CheckValue(1e21); err != nil {
		t.Fatalf("the store refuses a value the app's own check decides: %v", err)
	}
}
