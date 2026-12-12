package config

import (
	"os"
	"strings"
	"testing"
)

func TestConfigurationReferenceListsEverySetting(t *testing.T) {
	raw, err := os.ReadFile("../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ env, key string }
	rows := map[string]row{}
	for _, line := range strings.Split(string(raw), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 5 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`-") {
			continue
		}
		flag := strings.Trim(strings.TrimSpace(cells[1]), "`-")
		if _, twice := rows[flag]; twice {
			t.Errorf("-%s is in the table twice", flag)
		}
		rows[flag] = row{
			env: strings.Trim(strings.TrimSpace(cells[2]), "`"),
			key: strings.Trim(strings.TrimSpace(cells[3]), "`"),
		}
	}
	seen := map[string]bool{}
	for _, d := range Descriptors() {
		seen[d.Flag] = true
		got, ok := rows[d.Flag]
		if !ok {
			t.Errorf("docs/configuration.md has no row for -%s", d.Flag)
			continue
		}
		if got.env != d.Env {
			t.Errorf("-%s: the table says the environment variable is %q, the server's is %q", d.Flag, got.env, d.Env)
		}
		if got.key != d.Key {
			t.Errorf("-%s: the table says the config-file key is %q, the server's is %q", d.Flag, got.key, d.Key)
		}
	}
	for flag := range rows {
		if !seen[flag] && flag != "version" {
			t.Errorf("docs/configuration.md has a row for -%s, which the server does not accept", flag)
		}
	}
	if _, ok := rows["version"]; !ok {
		t.Error("the table lost its -version row")
	}
}
