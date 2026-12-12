package serversettings

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestGeneratedIndexIsCurrent(t *testing.T) {
	want, err := Render()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(Output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("web/src/settings/serverSettings.gen.ts differs from the registry: run go generate ./internal/serversettings, then pnpm typecheck")
	}
}

func TestEverySettingIsLaidOutInOneGroupAndTheLayoutAgreesWithTheRegistry(t *testing.T) {
	if err := checkLayout(Registry()); err != nil {
		t.Fatal(err)
	}
	var indexed []string
	for _, e := range Index() {
		indexed = append(indexed, e.Name)
	}
	var registered []string
	for _, d := range Registry() {
		registered = append(registered, d.Name)
	}
	slices.Sort(indexed)
	slices.Sort(registered)
	if !slices.Equal(indexed, registered) {
		t.Fatalf("the index lists %v, the registry %v", indexed, registered)
	}
}

func TestTheLayoutCheckRefusesWhatWouldDriftTheIndex(t *testing.T) {
	saved := layout
	t.Cleanup(func() { layout = saved })
	descs := Registry()
	cases := map[string]func(){
		"a setting in no group": func() {
			layout = slices.Clone(saved)
			layout[0].names = strings.Replace(saved[0].names, "push_contact", "", 1)
		},
		"a setting in two groups": func() {
			layout = slices.Clone(saved)
			layout[1].names += " push_contact"
		},
		"a name that isn't a setting": func() {
			layout = slices.Clone(saved)
			layout[1].names += " not_a_setting"
		},
		"a group laid out twice": func() {
			layout = append(slices.Clone(saved), saved[0])
		},
		"a renamed setting": func() {
			layout = slices.Clone(saved)
			layout[0].names = strings.Replace(saved[0].names, "push_contact", "push_contacts", 1)
		},
	}
	for name, change := range cases {
		change()
		if err := checkLayout(descs); err == nil {
			t.Errorf("%s: the layout check accepted it", name)
		}
		layout = saved
	}
	if err := checkLayout(descs); err != nil {
		t.Fatal(err)
	}
}

func TestTheIndexKeepsTheSettingTheHostPinsOffTheScreen(t *testing.T) {
	var off []string
	for _, e := range Index() {
		if !e.Screen {
			off = append(off, e.Name)
		}
	}
	if !slices.Equal(off, []string{"smtp_password_file"}) {
		t.Fatalf("settings kept off the screen: %v", off)
	}
}
