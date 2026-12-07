package agenttools

import (
	"strings"
	"testing"
)

func TestNoToolReachesTheServerSettingsOrTheirPreview(t *testing.T) {
	for _, d := range Definitions() {
		text := strings.ToLower(d.Name + " " + d.Description + " " + string(d.InputSchema))
		for _, word := range []string{"server-settings", "server_settings", "server settings", "impact"} {
			if strings.Contains(text, word) {
				t.Errorf("%s mentions %q", d.Name, word)
			}
		}
	}
}
