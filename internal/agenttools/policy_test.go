package agenttools

import (
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
)

func TestAModelDenialReachesAToolCallerWithItsCodeAndReason(t *testing.T) {
	var invalid errInvalid
	err := policyRefusal(&agentpolicy.DeniedError{Reason: agentpolicy.ReasonPersonalProvider})
	if !errors.As(err, &invalid) {
		t.Fatalf("%T is not a refusal the caller is told", err)
	}
	for _, want := range []string{string(apierr.CodeAgentPolicyModelDenied), string(agentpolicy.ReasonPersonalProvider)} {
		if !strings.Contains(string(invalid), want) {
			t.Fatalf("%q lacks %q", invalid, want)
		}
	}
}
