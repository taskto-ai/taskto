package apps

import (
	"encoding/json"
	"testing"
)

func TestTheButtonsOfANewRecordFormShareOneRow(t *testing.T) {
	all, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	for _, tpl := range all {
		for _, screen := range tpl.Definition.Screens {
			if screen.Name != "new" {
				continue
			}
			type component struct {
				ID       string   `json:"id"`
				Kind     string   `json:"component"`
				Children []string `json:"children"`
			}
			byID := map[string]component{}
			for _, raw := range screen.Components {
				var c component
				if err := json.Unmarshal(raw, &c); err != nil {
					t.Fatalf("%s: %v", tpl.ID, err)
				}
				byID[c.ID] = c
			}
			buttons := 0
			for _, c := range byID {
				direct := 0
				for _, child := range c.Children {
					if byID[child].Kind == "Button" {
						direct++
					}
				}
				buttons += direct
				if direct > 0 && c.Kind != "Row" {
					t.Errorf("%s: the new-record screen puts %d buttons directly in the %s %q, so they stack; they belong in one Row", tpl.ID, direct, c.Kind, c.ID)
				}
			}
			if buttons < 2 {
				t.Errorf("%s: the new-record screen has %d buttons, want Back and the one that saves", tpl.ID, buttons)
			}
		}
	}
}
