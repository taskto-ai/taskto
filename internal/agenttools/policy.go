package agenttools

import (
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
)

func policyRefusal(denied *agentpolicy.DeniedError) error {
	return errInvalid(string(apierr.CodeAgentPolicyModelDenied) + ": the workspace's agent policy doesn't allow that model (" + string(denied.Reason) + ")")
}
