package apps

import (
	"encoding/json"
	"strings"
	"testing"
)

func publicFormFixture() Definition {
	return Definition{Collection: Collection{Fields: []Field{{Name: "name", Type: TypeString}, {Name: "private", Type: TypeString}}}, Actions: map[string]Action{"save": {Kind: ActionInsert}}, Screens: []Screen{{Name: "form", Root: "layout", Components: []json.RawMessage{
		json.RawMessage(`{"id":"layout","component":"Column","children":["input","submit","label"]}`),
		json.RawMessage(`{"id":"input","component":"TextField","label":"Name","value":{"path":"/draft/name"}}`),
		json.RawMessage(`{"id":"label","component":"Text","text":"Send"}`),
		json.RawMessage(`{"id":"submit","component":"Button","child":"label","action":{"event":{"name":"save","context":{"name":{"path":"/draft/name"}}}}}`),
	}}}}
}

func TestPublicForm(t *testing.T) {
	def := publicFormFixture()
	spec, err := PublicForm(def, "form")
	if err != nil || len(spec.Fields) != 1 || spec.Fields[0].Name != "name" || spec.Action != "save" {
		t.Fatalf("spec = %+v, error = %v", spec, err)
	}
	tests := []struct {
		name, reason string
		change       func(*Definition)
	}{
		{"missing screen", "screen not found", func(d *Definition) { d.Screens = nil }},
		{"record screen", "record", func(d *Definition) { d.Screens[0].Record = true }},
		{"list", "not allowed", func(d *Definition) { d.Screens[0].Components[0] = json.RawMessage(`{"component":"List"}`) }},
		{"summary", "binding", func(d *Definition) {
			d.Screens[0].Components[2] = json.RawMessage(`{"component":"Text","text":{"path":"/total"}}`)
		}},
		{"record binding", "binding", func(d *Definition) {
			d.Screens[0].Components[2] = json.RawMessage(`{"component":"Text","text":{"path":"/record/name"}}`)
		}},
		{"photo", "not allowed", func(d *Definition) { d.Screens[0].Components[1] = json.RawMessage(`{"component":"PhotoInput"}`) }},
		{"effect", "effects", func(d *Definition) { d.Actions["save"] = Action{Kind: ActionInsert, Effects: []Effect{{}}} }},
		{"field outside the writes", "writes", func(d *Definition) { d.Actions["save"] = Action{Kind: ActionInsert, Writes: []string{"other"}} }},
		{"update", "insert", func(d *Definition) { d.Actions["save"] = Action{Kind: ActionUpdate} }},
		{"navigation", "navigation", func(d *Definition) { d.Actions["save"] = Action{Kind: ActionInsert, Then: "other"} }},
		{"extra context", "context", func(d *Definition) {
			d.Screens[0].Components[3] = json.RawMessage(`{"component":"Button","action":{"event":{"name":"save","context":{"name":{"path":"/draft/name"},"private":"secret"}}}}`)
		}},
		{"unknown input", "supported", func(d *Definition) {
			d.Screens[0].Components[1] = json.RawMessage(`{"component":"TextField","value":{"path":"/draft/missing"}}`)
		}},
		{"required field left out", "not in the form", func(d *Definition) { d.Collection.Fields[1].Required = true }},
		{"conditionally required field left out", "not in the form", func(d *Definition) {
			d.Collection.Fields[1].RequiredWhen = &Rule{}
		}},
		{"second button", "exactly one", func(d *Definition) {
			d.Screens[0].Components = append(d.Screens[0].Components, json.RawMessage(`{"component":"Button"}`))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := publicFormFixture()
			tt.change(&d)
			_, err := PublicForm(d, "form")
			if err == nil || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("error = %v, want %q", err, tt.reason)
			}
		})
	}
}
