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
		{"modal", "not allowed", func(d *Definition) {
			d.Screens[0].Components[0] = json.RawMessage(`{"id":"layout","component":"Modal","trigger":"label","content":"input"}`)
		}},
		{"button outside the screen's tree", "reached", func(d *Definition) {
			d.Screens[0].Components[0] = json.RawMessage(`{"id":"layout","component":"Column","children":["input","label"]}`)
		}},
		{"input outside the screen's tree", "reached", func(d *Definition) {
			d.Screens[0].Components[0] = json.RawMessage(`{"id":"layout","component":"Column","children":["submit","label"]}`)
		}},
		{"text outside the screen's tree", "reached", func(d *Definition) {
			d.Screens[0].Components = append(d.Screens[0].Components, json.RawMessage(`{"id":"orphan","component":"Text","text":"Hidden"}`))
		}},
		{"input inside the button", "inside the button", func(d *Definition) {
			d.Screens[0].Components[0] = json.RawMessage(`{"id":"layout","component":"Column","children":["submit","label"]}`)
			d.Screens[0].Components[3] = json.RawMessage(`{"id":"submit","component":"Button","child":"input","action":{"event":{"name":"save","context":{"name":{"path":"/draft/name"}}}}}`)
		}},
		{"no input", "at least one input", func(d *Definition) {
			d.Screens[0].Components[1] = json.RawMessage(`{"id":"input","component":"Text","text":"Hello"}`)
			d.Screens[0].Components[3] = json.RawMessage(`{"id":"submit","component":"Button","child":"label","action":{"event":{"name":"save","context":{}}}}`)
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

func TestAFormRefusalCarriesAClosedCode(t *testing.T) {
	tests := map[string]func(*Definition){
		ProblemScreenMissing: func(d *Definition) { d.Screens = nil },
		ProblemShowsRecord:   func(d *Definition) { d.Screens[0].Record = true },
		ProblemNotAllowed:    func(d *Definition) { d.Screens[0].Components[0] = json.RawMessage(`{"component":"List"}`) },
		ProblemBadInput: func(d *Definition) {
			d.Screens[0].Components[1] = json.RawMessage(`{"component":"TextField","value":{"path":"/draft/missing"}}`)
		},
		ProblemButtonAction: func(d *Definition) { d.Actions["save"] = Action{Kind: ActionUpdate} },
		ProblemContext: func(d *Definition) {
			d.Screens[0].Components[3] = json.RawMessage(`{"component":"Button","action":{"event":{"name":"save","context":{}}}}`)
		},
		ProblemRequiredField: func(d *Definition) { d.Collection.Fields[1].Required = true },
		ProblemBinding: func(d *Definition) {
			d.Screens[0].Components[2] = json.RawMessage(`{"component":"Text","text":{"path":"/total"}}`)
		},
		ProblemButtons: func(d *Definition) {
			d.Screens[0].Components = append(d.Screens[0].Components, json.RawMessage(`{"component":"Button"}`))
		},
		ProblemUnreachable: func(d *Definition) {
			d.Screens[0].Components[0] = json.RawMessage(`{"id":"layout","component":"Column","children":["input","label"]}`)
		},
		ProblemOutsideWrites: func(d *Definition) { d.Actions["save"] = Action{Kind: ActionInsert, Writes: []string{"other"}} },
		ProblemInputInButton: func(d *Definition) {
			d.Screens[0].Components[0] = json.RawMessage(`{"id":"layout","component":"Column","children":["submit","label"]}`)
			d.Screens[0].Components[3] = json.RawMessage(`{"id":"submit","component":"Button","child":"input","action":{"event":{"name":"save","context":{"name":{"path":"/draft/name"}}}}}`)
		},
		ProblemNoInput: func(d *Definition) {
			d.Screens[0].Components[1] = json.RawMessage(`{"id":"input","component":"Text","text":"Hello"}`)
		},
	}
	for code, change := range tests {
		d := publicFormFixture()
		change(&d)
		_, err := PublicForm(d, "form")
		if got := FormProblemCode(err); got != code {
			t.Errorf("%s: code %q, error %v", code, got, err)
		}
	}
	if FormProblemCode(nil) != "" {
		t.Error("a code for no error")
	}
}
