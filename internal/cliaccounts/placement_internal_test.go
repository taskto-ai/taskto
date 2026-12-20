package cliaccounts

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func TestAWorkersQuestionNeverCarriesAnApprovalsClassOrExpiry(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	out := withoutServerIDs([]cliworker.PermissionRequest{{ID: "q1", Tool: "Bash", Class: "write", ExpiresAt: &past}})
	if len(out) != 1 || out[0].Class != "" || out[0].ExpiresAt != nil {
		t.Fatalf("a worker's question kept the server's approval fields: %+v", out)
	}
}
