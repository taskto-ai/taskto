package conversations

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

func TestAModelFromAnotherPersonsAccountIsRefusedWhateverItsID(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	other := e.workspace(owner, member)
	c := owner.create(ws, nil)
	put := path(ws, fmt.Sprintf("/%d/model", c.ID))

	for _, provider := range []string{
		fmt.Sprintf("u%d-gateway", member.id),
		fmt.Sprintf("ws%d-gateway", other),
	} {
		rec := owner.expect(http.StatusBadRequest, http.MethodPut, put, map[string]any{"provider": provider, "model_id": "listed/only"})
		if got := decode[map[string]any](t, rec)["code"]; got != string(apierr.CodeModelUnknown) {
			t.Fatalf("%s: code = %v, want %s", provider, got, apierr.CodeModelUnknown)
		}
	}
	if got := e.rt.models[c.agentIDForTest(t, e)]; got != (agentrt.ModelRef{}) && got != defaultModel {
		t.Fatalf("the model changed to %+v", got)
	}

	mine := fmt.Sprintf("u%d-gateway", owner.id)
	owner.expect(http.StatusOK, http.MethodPut, put, map[string]any{"provider": mine, "model_id": "listed/only"})
	if got := e.rt.models[c.agentIDForTest(t, e)]; got != (agentrt.ModelRef{Provider: mine, ModelID: "listed/only"}) {
		t.Fatalf("the model is %+v, want the person's own account's listed model", got)
	}
}
