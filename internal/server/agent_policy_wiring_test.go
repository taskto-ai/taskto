package server

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func TestTheServersOwnAppsRoutesRefuseAConsentToAModelThePolicyDenies(t *testing.T) {
	s := newStack(t)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Notes", formDefinition("form", goodContext()), false)
	path := s.appsAt(s.one, s.team, fmt.Sprintf("/%d/agent-consent", app.id))
	model := map[string]any{"provider": "test", "model_id": "small"}

	s.allowOnlyModels(s.alice.cookie, s.one, 0, "other/model")
	code, body := s.browser(s.bob.cookie, http.MethodPut, path, model)
	if code != http.StatusForbidden || body["code"] != string(apierr.CodeAgentPolicyModelDenied) {
		t.Fatalf("consent to a denied model = %d %v, want 403 %s", code, body, apierr.CodeAgentPolicyModelDenied)
	}
	if got := s.scalar(`SELECT count(*) FROM app_agent_consents`); got != 0 {
		t.Fatalf("%d consents were saved for a denied model", got)
	}

	s.allowOnlyModels(s.alice.cookie, s.one, 1, "test/small")
	if code, body := s.browser(s.bob.cookie, http.MethodPut, path, model); code != http.StatusOK {
		t.Fatalf("consent to an allowed model = %d %v", code, body)
	}
}
