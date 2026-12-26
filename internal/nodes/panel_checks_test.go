package nodes

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
)

type panelCheckWords struct {
	Name   map[string]string `json:"name"`
	Repair map[string]string `json:"repair"`
}

func panelWords(t *testing.T, tag string) panelCheckWords {
	t.Helper()
	data, err := os.ReadFile("../../web/src/desktopPanel/locales/" + tag + "/panel.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Panel struct {
			Checks panelCheckWords `json:"checks"`
		} `json:"panel"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file.Panel.Checks
}

func TestTheDesktopPanelNamesEveryCheck(t *testing.T) {
	english, portuguese := panelWords(t, "en"), panelWords(t, "pt-BR")
	known, withFix := map[string]bool{}, regexp.MustCompile(`, fix: (?:[^"]|"[^"])|^"[^"]*", (?:"[^"]*"|\w+), (?:[^"]|"[^"])`)
	for path, table := range map[string]struct {
		check *regexp.Regexp
		least int
	}{
		"user_doctor.go":                  {regexp.MustCompile(`\{id: "([a-z-]+)", (what: .*)`), 15},
		"user_install_windows.go":         {regexp.MustCompile(`(?m)^\t\t\{"([a-z-]+)", (?:nil|found\(|i\.|func\()()`), 14},
		"doctor_json_windows.go":          {regexp.MustCompile(`(?m)^\t"([a-z-]+)": +\{("[^"]*", (?:"[^"]*"|\w+), .*)\},$`), 26},
		"../wininstall/doctor_windows.go": {regexp.MustCompile(`(?m)^\t\t\{"([a-z-]+)", (?:true|false), (?:true|false), ()`), 21},
	} {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		checks := table.check.FindAllStringSubmatch(string(source), -1)
		if len(checks) < table.least {
			t.Errorf("%s: %d checks were found, want at least %d", path, len(checks), table.least)
		}
		for _, check := range checks {
			id := check[1]
			known[id] = true
			if english.Name[id] == "" || portuguese.Name[id] == "" {
				t.Errorf("%s: the desktop panel has no name for the check %q", path, id)
			}
			if withFix.MatchString(check[2]) && (english.Repair[id] == "" || portuguese.Repair[id] == "") {
				t.Errorf("%s: the desktop panel has no fix for the check %q", path, id)
			}
		}
	}
	known["install"] = true
	for id := range english.Name {
		if !known[id] {
			t.Errorf("the desktop panel names %q, which is no check", id)
		}
	}
}
