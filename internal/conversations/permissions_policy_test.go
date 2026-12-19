package conversations

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
)

func codeOf(t *testing.T, status int, c *client, path string, body any) string {
	t.Helper()
	rec := c.expect(status, http.MethodPatch, path, body)
	return decode[map[string]any](t, rec)["code"].(string)
}

func TestTheOwnerCannotAllowEverythingUnderANeverPolicy(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	policy := agentpolicy.New(e.db)
	e.svc.SetAgentPolicy(policy)
	other := e.workspace(owner)
	conv := owner.create(ws, nil)
	elsewhere := owner.create(other, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	two := path(other, fmt.Sprintf("/%d", elsewhere.ID))

	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "allow_all"})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	policytest.Put(t, policy, ws, owner.id, nil, "never")

	if code := codeOf(t, http.StatusForbidden, owner, one, map[string]any{"cli_permissions": "allow_all"}); code != "agent_allow_all_denied" {
		t.Fatalf("code = %s", code)
	}
	got := decode[Conversation](t, owner.expect(http.StatusOK, http.MethodGet, one, nil))
	if got.CLIPermissions != "ask" {
		t.Fatalf("a refused change was stored: %+v", got)
	}
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"title": "renamed"})
	owner.expect(http.StatusOK, http.MethodPatch, two, map[string]any{"cli_permissions": "allow_all"})

	policytest.Put(t, policy, ws, owner.id, nil, "owner_may")
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "allow_all"})
}

func TestAnUnreadablePolicyRefusesAllowEverything(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.svc.SetAgentPolicy(policytest.Failing{})
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	owner.expect(http.StatusInternalServerError, http.MethodPatch, one, map[string]any{"cli_permissions": "allow_all"})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
}
