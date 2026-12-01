package apps

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func withAgentEffect(mutate func(d *Definition, e *Effect)) Definition {
	d := notesDefinition()
	a := d.Actions["add_note"]
	e := a.Effects[0]
	if mutate != nil {
		mutate(&d, &e)
	}
	a.Effects = []Effect{e}
	d.Actions["add_note"] = a
	return d
}

func TestARunAgentEffectIsCheckedAndNeedsItsCapability(t *testing.T) {
	d, err := withAgentEffect(nil).Check()
	if err != nil {
		t.Fatal(err)
	}
	if d.DefinitionVersion != DefinitionVersion || DefinitionVersion < agentEffectsVersion {
		t.Fatalf("version %d", d.DefinitionVersion)
	}
	if !slices.Contains(d.Requires, EffectCapability(EffectRunAgent)) {
		t.Fatalf("requires = %v", d.Requires)
	}
	if !slices.Contains(Capabilities(), EffectCapability(EffectRunAgent)) {
		t.Fatal("the catalog doesn't list the capability")
	}
	when, err := withAgentEffect(func(_ *Definition, e *Effect) {
		e.When = &Rule{Field: "text", Op: OpEq, Value: "x"}
	}).Check()
	if err != nil || len(when.Actions["add_note"].Effects) != 1 {
		t.Fatalf("with a condition: %v", err)
	}
}

func TestARunAgentEffectThatIsNotValidIsRefused(t *testing.T) {
	long := strings.Repeat("a", maxTemplatePrompt+1)
	cases := map[string]func(d *Definition, e *Effect){
		"no prompt":             func(_ *Definition, e *Effect) { e.Prompt = "" },
		"a prompt of spaces":    func(_ *Definition, e *Effect) { e.Prompt = "  \n " },
		"a hole that isn't one": func(_ *Definition, e *Effect) { e.Prompt = "Summarize {{nothing}}" },
		"a prompt that is long": func(_ *Definition, e *Effect) { e.Prompt = long },
		"no result field":       func(_ *Definition, e *Effect) { e.ResultField = "" },
		"an unknown result":     func(_ *Definition, e *Effect) { e.ResultField = "reply" },
		"a result that is a number": func(d *Definition, e *Effect) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "score", Type: TypeNumber})
			e.ResultField = "score"
		},
		"a capture field as result": func(d *Definition, e *Effect) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "photo", Type: TypeAttachment})
			e.ResultField = "photo"
		},
		"a result that is short": func(d *Definition, e *Effect) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "tiny", Type: TypeString, MaxLength: minResultLength - 1})
			e.ResultField = "tiny"
		},
		"a location in the prompt": func(d *Definition, e *Effect) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "place", Type: TypeLocation})
			e.Prompt = "Describe {{place}}"
		},
		"a photo in the prompt": func(d *Definition, e *Effect) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "photo", Type: TypeAttachment})
			e.Prompt = "Describe {{photo}}"
		},
		"a signature in the prompt": func(d *Definition, e *Effect) {
			d.Collection.Fields = append(d.Collection.Fields, Field{Name: "sign", Type: TypeSignature})
			e.Prompt = "Describe {{sign}}"
		},
		"a key of another kind": func(_ *Definition, e *Effect) { e.Title = "x" },
		"a space":               func(_ *Definition, e *Effect) { e.SpaceID = 1 },
		"a model":               func(_ *Definition, e *Effect) { e.Integration = "gpt" },
		"two in one action": func(d *Definition, e *Effect) {
			a := d.Actions["add_note"]
			a.Effects = []Effect{*e}
			d.Actions["add_note"] = a
			e.Name = ""
			second := *e
			a.Effects = append(a.Effects, second)
			d.Actions["add_note"] = a
		},
		"on an action that deletes": func(d *Definition, e *Effect) {
			d.Actions["add_note"] = Action{Kind: ActionDelete}
			d.Actions["drop"] = Action{Kind: ActionDelete, Effects: []Effect{*e}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			d := notesDefinition()
			a := d.Actions["add_note"]
			e := a.Effects[0]
			mutate(&d, &e)
			if name != "two in one action" && name != "on an action that deletes" {
				a.Effects = []Effect{e}
				d.Actions["add_note"] = a
			}
			if _, err := d.Check(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Check = %v, want it refused", err)
			}
		})
	}
}

func TestARunAgentEffectIsForVersionFiveAndUp(t *testing.T) {
	for _, version := range []int{1, 2, 3, 4} {
		d := withAgentEffect(nil)
		d.DefinitionVersion = version
		if _, err := d.Check(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("version %d: Check = %v, want it refused", version, err)
		}
	}
	d := withAgentEffect(nil)
	d.DefinitionVersion = agentEffectsVersion
	if _, err := d.Check(); err != nil {
		t.Fatalf("version %d: %v", agentEffectsVersion, err)
	}
	old := notesDefinition()
	a := old.Actions["add_note"]
	a.Effects = nil
	old.Actions["add_note"] = a
	old.DefinitionVersion = 4
	if _, err := old.Check(); err != nil {
		t.Fatalf("a version 4 definition with no agent effect: %v", err)
	}
}

func TestTheRunAgentPromptIsFilledFromTheRecordAndCut(t *testing.T) {
	d := withAgentEffect(func(_ *Definition, e *Effect) { e.Prompt = "Note {{id}}:\n{{text}}\nmore" })
	checked, err := d.Check()
	if err != nil {
		t.Fatal(err)
	}
	e := checked.Actions["add_note"].Effects[0]
	p := e.payload(checked.Collection, map[string]any{"text": "first\nsecond\x00"}, 7)
	if p.Prompt != "Note 7:\nfirst\nsecond\nmore" || p.ResultField != "summary" {
		t.Fatalf("payload = %+v", p)
	}
	p = e.payload(checked.Collection, map[string]any{"text": strings.Repeat("é", maxPromptBytes)}, 7)
	if len(p.Prompt) > maxPromptBytes {
		t.Fatalf("the prompt is %d bytes", len(p.Prompt))
	}
}
