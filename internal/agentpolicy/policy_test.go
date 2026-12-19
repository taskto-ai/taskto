package agentpolicy_test

import (
	"errors"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/providers"
)

func TestTheClassesAreTheToolClasses(t *testing.T) {
	var want []string
	for _, c := range agenttools.Classes() {
		want = append(want, string(c))
	}
	if got := agentpolicy.Classes(); !slices.Equal(got, want) {
		t.Fatalf("classes = %v, want %v", got, want)
	}
}

func everyRequest() []agentpolicy.Request {
	var all []agentpolicy.Request
	for _, c := range agentpolicy.Classes() {
		all = append(all, agentpolicy.Request{Workspace: 1, Kind: agentpolicy.KindToolCall, Class: c})
	}
	for _, source := range []agentpolicy.Source{agentpolicy.SourceServer, agentpolicy.SourceWorkspace, agentpolicy.SourcePersonalProvider, agentpolicy.SourcePersonalCLI} {
		for _, model := range []string{"", "a/one", "a/two", "b/three"} {
			all = append(all, agentpolicy.Request{Workspace: 1, Kind: agentpolicy.KindModelUse, Model: model, Source: source})
		}
	}
	all = append(all, agentpolicy.Request{Workspace: 1, Kind: agentpolicy.KindAllowAll})
	for space := int64(1); space <= 4; space++ {
		all = append(all, agentpolicy.Request{Workspace: 1, Kind: agentpolicy.KindSpaceAccess, Space: space})
	}
	return all
}

func TestWithNoPolicyEveryRequestIsAllowed(t *testing.T) {
	for _, req := range everyRequest() {
		d, err := agentpolicy.Default().Admit(req)
		if err != nil || !d.Allowed || d.Reason != "" {
			t.Errorf("%+v = %+v, %v", req, d, err)
		}
	}
}

func TestEachKindDeniesWithItsOwnReason(t *testing.T) {
	policy := agentpolicy.Default()
	policy.DeniedClasses = []string{"destructive", "browser"}
	policy.AllowedModels = []string{"a/one"}
	policy.DenyPersonalProviders = true
	policy.DenyPersonalCLILogins = true
	policy.AllowAll = agentpolicy.AllowAllNever
	policy.DeniedSpaces = []agentpolicy.SpaceRef{{ID: 2, Generation: 2}}
	cases := []struct {
		name string
		req  agentpolicy.Request
		want agentpolicy.Reason
	}{
		{"a denied class", agentpolicy.Request{Kind: agentpolicy.KindToolCall, Class: "destructive"}, agentpolicy.ReasonToolClass},
		{"another denied class", agentpolicy.Request{Kind: agentpolicy.KindToolCall, Class: "browser"}, agentpolicy.ReasonToolClass},
		{"a class that is not denied", agentpolicy.Request{Kind: agentpolicy.KindToolCall, Class: "read"}, ""},
		{"a listed model", agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: "a/one", Source: agentpolicy.SourceServer}, ""},
		{"a model that is not listed", agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: "a/two", Source: agentpolicy.SourceWorkspace}, agentpolicy.ReasonModel},
		{"no model name under an allow-list", agentpolicy.Request{Kind: agentpolicy.KindModelUse, Source: agentpolicy.SourceServer}, agentpolicy.ReasonModel},
		{"a personal provider account", agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: "a/one", Source: agentpolicy.SourcePersonalProvider}, agentpolicy.ReasonPersonalProvider},
		{"a personal CLI login", agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: "a/one", Source: agentpolicy.SourcePersonalCLI}, agentpolicy.ReasonPersonalCLI},
		{"allow everything", agentpolicy.Request{Kind: agentpolicy.KindAllowAll}, agentpolicy.ReasonAllowAll},
		{"a denied space", agentpolicy.Request{Kind: agentpolicy.KindSpaceAccess, Space: 2}, agentpolicy.ReasonSpace},
		{"another space", agentpolicy.Request{Kind: agentpolicy.KindSpaceAccess, Space: 3}, ""},
	}
	for _, c := range cases {
		d, err := policy.Admit(c.req)
		if err != nil || d.Allowed != (c.want == "") || d.Reason != c.want {
			t.Errorf("%s: %+v, %v, want reason %q", c.name, d, err, c.want)
		}
	}
}

func TestSwitchesDenyOnlyTheirOwnSource(t *testing.T) {
	policy := agentpolicy.Default()
	policy.DenyPersonalProviders = true
	for source, want := range map[agentpolicy.Source]bool{
		agentpolicy.SourceServer: true, agentpolicy.SourceWorkspace: true, agentpolicy.SourcePersonalProvider: false, agentpolicy.SourcePersonalCLI: true,
	} {
		d, err := policy.Admit(agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: "m", Source: source})
		if err != nil || d.Allowed != want {
			t.Errorf("%s = %+v, %v", source, d, err)
		}
	}
	policy = agentpolicy.Default()
	policy.DenyPersonalCLILogins = true
	for source, want := range map[agentpolicy.Source]bool{
		agentpolicy.SourceServer: true, agentpolicy.SourceWorkspace: true, agentpolicy.SourcePersonalProvider: true, agentpolicy.SourcePersonalCLI: false,
	} {
		d, err := policy.Admit(agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: "m", Source: source})
		if err != nil || d.Allowed != want {
			t.Errorf("%s = %+v, %v", source, d, err)
		}
	}
}

func TestARequestOutsideTheClosedKindsIsRefusedWithAnError(t *testing.T) {
	for name, req := range map[string]agentpolicy.Request{
		"no kind":                               {},
		"an unknown kind":                       {Kind: "chat"},
		"an unknown class":                      {Kind: agentpolicy.KindToolCall, Class: "magic"},
		"no class":                              {Kind: agentpolicy.KindToolCall},
		"no source":                             {Kind: agentpolicy.KindModelUse, Model: "m"},
		"an unknown source":                     {Kind: agentpolicy.KindModelUse, Model: "m", Source: "elsewhere"},
		"a model name too big":                  {Kind: agentpolicy.KindModelUse, Model: strings.Repeat("m", providers.MaxModelUnits+1), Source: agentpolicy.SourceServer},
		"a model name of too many code units":   {Kind: agentpolicy.KindModelUse, Model: strings.Repeat("\U0001F600", providers.MaxModelUnits/2+1), Source: agentpolicy.SourceServer},
		"a model name with a control character": {Kind: agentpolicy.KindModelUse, Model: "a\x00b", Source: agentpolicy.SourceServer},
		"a model name that is not UTF-8":        {Kind: agentpolicy.KindModelUse, Model: "a\xffb", Source: agentpolicy.SourceServer},
		"no space":                              {Kind: agentpolicy.KindSpaceAccess},
	} {
		d, err := agentpolicy.Default().Admit(req)
		if !errors.Is(err, agentpolicy.ErrInvalidRequest) || d.Allowed {
			t.Errorf("%s = %+v, %v", name, d, err)
		}
	}
}

func randomPolicy(r *rand.Rand) agentpolicy.Policy {
	p := agentpolicy.Default()
	for _, c := range agentpolicy.Classes() {
		if r.Intn(3) == 0 {
			p.DeniedClasses = append(p.DeniedClasses, c)
		}
	}
	for _, m := range []string{"a/one", "a/two", "b/three"} {
		if r.Intn(3) == 0 {
			p.AllowedModels = append(p.AllowedModels, m)
		}
	}
	p.DenyPersonalProviders = r.Intn(2) == 0
	p.DenyPersonalCLILogins = r.Intn(2) == 0
	if r.Intn(2) == 0 {
		p.AllowAll = agentpolicy.AllowAllNever
	}
	for space := int64(1); space <= 4; space++ {
		if r.Intn(3) == 0 {
			p.DeniedSpaces = append(p.DeniedSpaces, agentpolicy.SpaceRef{ID: space, Generation: space})
		}
	}
	return p
}

func TestNoPolicyFieldGrantsWhatNoPolicyWouldRefuse(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	requests := everyRequest()
	for range 500 {
		p := randomPolicy(r)
		for _, req := range requests {
			got, err := p.Admit(req)
			if err != nil {
				t.Fatal(err)
			}
			base, err := agentpolicy.Default().Admit(req)
			if err != nil {
				t.Fatal(err)
			}
			if got.Allowed && !base.Allowed {
				t.Fatalf("policy %+v allows %+v which no policy refuses", p, req)
			}
			if got.Allowed != (got.Reason == "") {
				t.Fatalf("decision %+v has a reason exactly when it denies", got)
			}
		}
	}
}

func TestDenyingMoreNeverAllowsMore(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	requests := everyRequest()
	for range 300 {
		p := randomPolicy(r)
		tighter := p
		tighter.DeniedClasses = append(slices.Clone(p.DeniedClasses), agentpolicy.Classes()[r.Intn(6)])
		tighter.DenyPersonalProviders = tighter.DenyPersonalProviders || r.Intn(2) == 0
		tighter.DenyPersonalCLILogins = tighter.DenyPersonalCLILogins || r.Intn(2) == 0
		tighter.AllowAll = agentpolicy.AllowAllNever
		tighter.DeniedSpaces = append(slices.Clone(p.DeniedSpaces), agentpolicy.SpaceRef{ID: int64(1 + r.Intn(4)), Generation: 9})
		if len(p.AllowedModels) > 0 {
			tighter.AllowedModels = p.AllowedModels[:len(p.AllowedModels)-1]
			if len(tighter.AllowedModels) == 0 {
				tighter.AllowedModels = []string{"nothing/listed"}
			}
		}
		for _, req := range requests {
			was, _ := p.Admit(req)
			now, _ := tighter.Admit(req)
			if now.Allowed && !was.Allowed {
				t.Fatalf("tightening %+v into %+v allows %+v", p, tighter, req)
			}
		}
	}
}

func TestEveryReasonIsListedOnce(t *testing.T) {
	seen := map[agentpolicy.Reason]bool{}
	for _, reason := range agentpolicy.Reasons() {
		if reason == "" || seen[reason] {
			t.Fatalf("reason %q is empty or listed twice", reason)
		}
		seen[reason] = true
	}
	policy := agentpolicy.Default()
	policy.DeniedClasses = agentpolicy.Classes()
	policy.AllowedModels = []string{"x"}
	policy.DenyPersonalProviders, policy.DenyPersonalCLILogins = true, true
	policy.AllowAll = agentpolicy.AllowAllNever
	policy.DeniedSpaces = []agentpolicy.SpaceRef{{ID: 1, Generation: 1}}
	reached := map[agentpolicy.Reason]bool{}
	for _, req := range []agentpolicy.Request{
		{Kind: agentpolicy.KindToolCall, Class: "read"},
		{Kind: agentpolicy.KindModelUse, Model: "y", Source: agentpolicy.SourceServer},
		{Kind: agentpolicy.KindModelUse, Model: "x", Source: agentpolicy.SourcePersonalProvider},
		{Kind: agentpolicy.KindModelUse, Model: "x", Source: agentpolicy.SourcePersonalCLI},
		{Kind: agentpolicy.KindAllowAll},
		{Kind: agentpolicy.KindSpaceAccess, Space: 1},
	} {
		d, err := policy.Admit(req)
		if err != nil || d.Allowed {
			t.Fatalf("%+v = %+v, %v", req, d, err)
		}
		reached[d.Reason] = true
	}
	for reason := range seen {
		if !reached[reason] {
			t.Errorf("no request reaches %q", reason)
		}
	}
}

func TestAdmitAcceptsAModelNameAsLongAsTheProvidersDo(t *testing.T) {
	for name, model := range map[string]string{
		"256 code units":        strings.Repeat("m", providers.MaxModelUnits),
		"128 astral characters": strings.Repeat("\U0001F600", providers.MaxModelUnits/2),
		"a space inside":        "gpt 5",
	} {
		if !providers.ValidModelID(model) {
			t.Fatalf("%s is not a model name for providers", name)
		}
		p := agentpolicy.Default()
		p.AllowedModels = []string{model}
		d, err := p.Admit(agentpolicy.Request{Kind: agentpolicy.KindModelUse, Model: model, Source: agentpolicy.SourceServer})
		if err != nil || !d.Allowed {
			t.Errorf("%s = %+v, %v", name, d, err)
		}
	}
}
