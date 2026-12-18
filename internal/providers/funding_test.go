package providers

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

func TestAWorkspaceProviderIsFundedByAWorkspaceKeyOnlyWhenItHoldsOne(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	expect(t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("keyed", localURL, ptr("sk-0123456789"))), http.StatusCreated)
	expect(t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("keyless", localURL, nil)), http.StatusCreated)
	ctx := context.Background()
	for provider, want := range map[string]Scope{
		fmt.Sprintf("ws%d-keyed", ws):      ScopeWorkspace,
		fmt.Sprintf("ws%d-keyless", ws):    "",
		fmt.Sprintf("ws%d-gone", ws):       "",
		fmt.Sprintf("ws%d-keyed", ws+1000): "",
		fmt.Sprintf("u%d-mine", owner.id):  ScopeUser,
		"server-wide":                      "",
		"cli-claude":                       "",
	} {
		got, err := FundedBy(ctx, e.db, provider)
		if err != nil || got != want {
			t.Errorf("FundedBy(%q) = %q, %v, want %q", provider, got, err, want)
		}
	}
}

func TestAWorkspaceProviderWithAnOwnerPastTheLargestIDHasNoFunding(t *testing.T) {
	e := newEnv(t)
	got, err := FundedBy(context.Background(), e.db, "ws99999999999999999999-acme")
	if err != nil || got != "" {
		t.Fatalf("FundedBy = %q, %v, want none", got, err)
	}
}
