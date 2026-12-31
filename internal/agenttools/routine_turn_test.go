package agenttools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func TestAnUnattendedTurnNeverReachesTheBrowserOrAConnector(t *testing.T) {
	refused := func(name string) bool {
		_, err := (&Service{}).CallContent(t.Context(), Caller{Conversation: 1, CLITurn: true, Unattended: true}, name, json.RawMessage(`{}`))
		var r *Refusal
		return errors.As(err, &r) && r == unattendedToolRefusal && r.Code == apierr.CodeAgentToolDenied
	}
	browsers := 0
	for _, d := range Definitions() {
		if strings.HasPrefix(d.Name, "browser_") {
			browsers++
			if !refused(d.Name) {
				t.Errorf("%s was not refused", d.Name)
			}
		} else if !UnattendedMayUse(d.Name) {
			t.Errorf("%s is refused", d.Name)
		}
	}
	if browsers == 0 || !refused(ConnectorPrefix+"1_SYNC") {
		t.Fatalf("%d browser tools, or a connector was not refused", browsers)
	}
}
