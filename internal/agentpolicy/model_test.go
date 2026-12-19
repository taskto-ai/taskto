package agentpolicy

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

type fixed struct {
	decision Decision
	err      error
	asked    []Request
}

func (f *fixed) Admit(_ context.Context, r Request) (Decision, error) {
	f.asked = append(f.asked, r)
	return f.decision, f.err
}

func TestProviderSourceFollowsTheProviderIDsNamespace(t *testing.T) {
	for provider, want := range map[string]Source{
		"u7-mine": SourcePersonalProvider, "ws3-team": SourceWorkspace, "acme": SourceServer, "cli-claude": SourceServer, "user-x": SourceServer, "ws-x": SourceServer,
	} {
		if got := ProviderSource(provider); got != want {
			t.Errorf("%s = %s, want %s", provider, got, want)
		}
	}
}

func TestAdmitModelAsksForTheModelsNameAndSourceInTheWorkspace(t *testing.T) {
	a := &fixed{decision: Decision{Allowed: true}}
	if err := AdmitModel(t.Context(), a, 0, 4, SourcePersonalCLI, "cli-claude", "opus"); err != nil {
		t.Fatal(err)
	}
	want := Request{Workspace: 4, Kind: KindModelUse, Model: "cli-claude/opus", Source: SourcePersonalCLI}
	if len(a.asked) != 1 || a.asked[0] != want {
		t.Fatalf("asked %+v, want %+v", a.asked, want)
	}
}

func TestADenialIsADeniedErrorWithItsReasonAndAForbiddenAPIError(t *testing.T) {
	a := &fixed{decision: Decision{Reason: ReasonModel}}
	err := AdmitModel(t.Context(), a, 0, 1, SourceServer, "acme", "x")
	denied, ok := AsDenied(err)
	if !ok || denied.Reason != ReasonModel {
		t.Fatalf("err = %v", err)
	}
	api := denied.API()
	if api.Status != http.StatusForbidden || api.Code != apierr.CodeAgentPolicyModelDenied || api.Params["reason"] != string(ReasonModel) {
		t.Fatalf("api = %+v", api)
	}
}

func TestAPolicyThatCannotBeReadRefusesAndIsNotADenial(t *testing.T) {
	boom := errors.New("read failed")
	err := AdmitModel(t.Context(), &fixed{err: boom}, 0, 1, SourceServer, "acme", "x")
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := AsDenied(err); ok {
		t.Fatal("a read error was reported as a denial")
	}
	if err := UsableModel(t.Context(), &fixed{err: boom}, 1, 1, "acme", "x"); !errors.Is(err, boom) {
		t.Fatalf("usable err = %v", err)
	}
}

func TestUsableModelRefusesAnotherPersonsProviderWithoutAskingThePolicy(t *testing.T) {
	a := &fixed{decision: Decision{Allowed: true}}
	for _, provider := range []string{"u2-theirs", "ws9-other"} {
		if err := UsableModel(t.Context(), a, 1, 5, provider, "m"); !errors.Is(err, ErrModelUnusable) {
			t.Fatalf("%s: %v", provider, err)
		}
	}
	if len(a.asked) != 0 {
		t.Fatalf("the policy was asked %d times about models the person can't use", len(a.asked))
	}
	if err := UsableModel(t.Context(), a, 1, 5, "u1-mine", "m"); err != nil {
		t.Fatal(err)
	}
	if len(a.asked) != 1 || a.asked[0].Source != SourcePersonalProvider {
		t.Fatalf("asked %+v", a.asked)
	}
}

func TestAMissingPolicyRefusesInsteadOfAllowing(t *testing.T) {
	if err := UsableModel(t.Context(), nil, 1, 1, "acme", "x"); !errors.Is(err, ErrNoPolicy) {
		t.Fatalf("UsableModel with no policy = %v, want ErrNoPolicy", err)
	}
	if err := AdmitModel(t.Context(), nil, 0, 1, SourceServer, "acme", "x"); !errors.Is(err, ErrNoPolicy) {
		t.Fatalf("AdmitModel with no policy = %v, want ErrNoPolicy", err)
	}
}
