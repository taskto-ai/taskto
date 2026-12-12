package mcpserver

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func TestTheNodeEndpointRefusesASpaceKeptOffDevicesAndTheOtherEndpointsDoNot(t *testing.T) {
	r := newNodeRig(t)
	f := r.f
	args := fmt.Sprintf(`{"space_id":%d}`, f.spaceA)
	turns := f.forTurns(false, f.callerA)
	callTurn := func() (int, bool, string) {
		return callTool(t, turns, "", "list_boards", map[string]any{"space_id": f.spaceA})
	}
	callToken := func() (int, bool, string) {
		return callTool(t, f.endpoint, tokenA, "list_boards", map[string]any{"space_id": f.spaceA})
	}

	for _, off := range []bool{false, true, false} {
		value := 1
		if off {
			value = 0
		}
		if _, err := f.db.Exec(`UPDATE spaces SET offline_downloads = ? WHERE id = ?`, value, f.spaceA); err != nil {
			t.Fatal(err)
		}
		text, isError := resultText(t, r.post(t, toolCall(1, "list_boards", args), "application/json"))
		switch {
		case off && (!isError || !strings.Contains(text, string(apierr.CodeSpaceKeptOffComputers))):
			t.Fatalf("the node's call with offline downloads off: %v %s", isError, text)
		case !off && (isError || !strings.Contains(text, `"name":"Personal"`)):
			t.Fatalf("the node's call with offline downloads on: %v %s", isError, text)
		}
		for name, call := range map[string]func() (int, bool, string){"turn": callTurn, "token": callToken} {
			status, isError, text := call()
			if status != http.StatusOK || isError || !strings.Contains(text, `"name":"Personal"`) {
				t.Fatalf("the %s endpoint with offline downloads off=%v: %d %v %s", name, off, status, isError, text)
			}
		}
	}
}
