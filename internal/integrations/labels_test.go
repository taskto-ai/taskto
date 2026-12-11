package integrations

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestRegistryHasEnglishLabels(t *testing.T) {
	data, err := os.ReadFile("../../web/src/i18n/locales/en/settings/integrations.json")
	if err != nil {
		t.Fatal(err)
	}
	var locale map[string]any
	if err := json.Unmarshal(data, &locale); err != nil {
		t.Fatal(err)
	}
	lookup := func(path ...string) string {
		var value any = locale
		for _, key := range path {
			m, ok := value.(map[string]any)
			if !ok {
				return ""
			}
			value = m[key]
		}
		s, _ := value.(string)
		return strings.TrimSpace(s)
	}
	require := func(group, code string) {
		t.Helper()
		path := append([]string{"settings", "integrations", group}, strings.Split(code, ".")...)
		if lookup(path...) == "" {
			t.Errorf("missing settings.integrations.%s.%s", group, code)
		}
	}
	for _, p := range Providers() {
		require("provider", p.ID())
		for _, s := range p.Settings() {
			require("setting", s.Name)
			for _, option := range s.Options {
				require("settingOption", option)
			}
		}
		for _, s := range p.Secrets() {
			if lookup("settings", "integrations", "secretOf", p.ID(), s.Name) == "" {
				require("secret", s.Name)
			}
		}
	}
}
