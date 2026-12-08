package conversations

import (
	"fmt"
	"net/http"
	"testing"
)

func TestArchivingAConversationTellsTheHookOnceAndOtherChangesDoNot(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	var got []int64
	e.svc.OnArchive(func(id int64) { got = append(got, id) })
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"title": "Renamed"})
	if len(got) != 0 {
		t.Fatalf("a rename told the hook: %v", got)
	}
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"archived": false})
	if len(got) != 0 {
		t.Fatalf("an unarchive told the hook: %v", got)
	}
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"archived": true})
	if len(got) != 1 || got[0] != conv.ID {
		t.Fatalf("hook = %v, want [%d]", got, conv.ID)
	}
}
