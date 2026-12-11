package config

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestEveryCLIWorkerModeHasWordsInTheWebApp(t *testing.T) {
	for _, tag := range []string{"en", "pt-BR"} {
		data, err := os.ReadFile("../../web/src/i18n/locales/" + tag + "/settings/server.json")
		if err != nil {
			t.Fatal(err)
		}
		var locale struct {
			Settings struct {
				Server struct {
					Worded map[string]map[string]string `json:"worded"`
				} `json:"server"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(data, &locale); err != nil {
			t.Fatal(err)
		}
		words := locale.Settings.Server.Worded["cli_workers"]
		for _, mode := range CLIWorkerModes {
			if words[mode] == "" {
				t.Errorf("%s: no words for the cli_workers mode %q", tag, mode)
			}
			if _, err := Load([]string{"-cli-workers", mode, "-cli-worker-socket", "/run/w.sock"}, env(nil), nil); err != nil {
				t.Errorf("the mode %q of the list is refused: %v", mode, err)
			}
		}
		for mode := range words {
			if !slices.Contains(CLIWorkerModes, mode) {
				t.Errorf("%s: words for %q, which the server does not accept", tag, mode)
			}
		}
	}
}
