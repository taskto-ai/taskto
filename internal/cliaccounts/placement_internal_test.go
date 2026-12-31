package cliaccounts

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func TestAComputersQuestionNeverCarriesAnApprovalsClassOrExpiry(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	out := withoutServerIDs([]cliworker.PermissionRequest{{ID: "q1", Tool: "Bash", Class: "write", ExpiresAt: &past}}, false)
	if len(out) != 1 || out[0].Class != "" || out[0].ExpiresAt != nil {
		t.Fatalf("a computer's question kept the server's approval fields: %+v", out)
	}
}

func TestTheServersOwnWorkersQuestionKeepsOnlyItsDeadline(t *testing.T) {
	until := time.Now().Add(time.Hour)
	out := withoutServerIDs([]cliworker.PermissionRequest{{ID: "q1", Tool: "Bash", Class: "write", ExpiresAt: &until}}, true)
	if len(out) != 1 || out[0].Class != "" || out[0].ExpiresAt != &until {
		t.Fatalf("questions = %+v", out)
	}
}
