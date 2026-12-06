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
			parents := map[string]int{}
			for _, c := range byID {
				for _, child := range c.Children {
					if byID[child].Kind == "Button" {
						parents[c.ID]++
					}
				}
			}
			if len(parents) != 1 {
				t.Errorf("%s: the new-record screen's buttons are in %d parents %v, want all in one Row", tpl.ID, len(parents), parents)
				continue
			}
			for id, n := range parents {
				if byID[id].Kind != "Row" {
					t.Errorf("%s: the new-record screen puts %d buttons directly in the %s %q, so they stack; they belong in one Row", tpl.ID, n, byID[id].Kind, id)
				}
				if n < 2 {
					t.Errorf("%s: the new-record screen has %d button in its Row, want Back and the one that saves", tpl.ID, n)
				}
			}
		}
	}
}
