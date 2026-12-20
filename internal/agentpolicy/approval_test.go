package agentpolicy

import (
	"context"
	"errors"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func withApprovals(denied, approvals []string) func(*Policy) {
	return func(p *Policy) {
		p.DeniedClasses = denied
		p.ApprovalClasses = approvals
	}
}

func TestApprovalClassesAreSavedSortedAndReadBack(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	saved, changed, err := w.svc.Save(ctx, w.ws, w.ann, update(0, withApprovals(nil, []string{"write", "browser", "write", "computer"})))
	if err != nil || !changed || !slices.Equal(saved.ApprovalClasses, []string{"browser", "computer", "write"}) {
		t.Fatalf("%+v, %v, %v", saved, changed, err)
	}
	got, err := w.svc.Get(ctx, w.ws)
	if err != nil || !slices.Equal(got.ApprovalClasses, saved.ApprovalClasses) || got.Version != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	if other, err := w.svc.Get(ctx, w.other); err != nil || len(other.ApprovalClasses) != 0 {
		t.Fatalf("another workspace's policy = %+v, %v", other, err)
	}
}

func TestOnlyApprovableClassesAreRefusedWithAClosedReasonAndRecordNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, class := range []string{"read", "magic", ""} {
		_, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, withApprovals(nil, []string{"write", class})))
		var invalid *InvalidError
		if !errors.As(err, &invalid) || invalid.Reason != InvalidApprovalClass {
			t.Fatalf("%q: %v", class, err)
		}
		if api := invalid.API(); api.Code != apierr.CodeAgentPolicyInvalid || api.Params["reason"] != "approval_class" {
			t.Fatalf("%q: %+v", class, api)
		}
	}
	if got := w.scalar(`SELECT count(*) FROM agent_policies`) + int64(len(w.events())); got != 0 {
		t.Fatalf("%d rows or events after refusals", got)
	}
	if slices.Contains(ApprovableClasses(), "read") || len(ApprovableClasses()) != len(Classes())-1 {
		t.Fatalf("approvable classes = %v", ApprovableClasses())
	}
}

func TestOnlyAnAdminOfTheWorkspaceSavesApprovalClasses(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, c := range map[string]struct{ workspace, user int64 }{
		"a member":                      {w.ws, w.bob},
		"an admin of another workspace": {w.other, w.ann},
	} {
		_, _, err := w.svc.Save(ctx, c.workspace, c.user, update(0, withApprovals(nil, []string{"write"})))
		if !errors.Is(err, ErrNotAdmin) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, ws := range []int64{w.ws, w.other} {
		if p, _ := w.svc.Get(ctx, ws); p.Version != 0 || len(p.ApprovalClasses) != 0 {
			t.Fatalf("a refused save changed workspace %d: %+v", ws, p)
		}
	}
	if got := len(w.events()); got != 0 {
		t.Fatalf("%d events", got)
	}
}

func TestTheAuditEventNamesTheApprovalFieldAndNoValue(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, withApprovals(nil, []string{"destructive", "write"}))); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(1, withApprovals(nil, []string{"destructive", "write"}))); err != nil {
		t.Fatal(err)
	}
	events := w.events()
	if len(events) != 1 {
		t.Fatalf("%d events, want one: saving the same list records nothing", len(events))
	}
	if got := events[0]["fields"]; len(events[0]) != 2 || !slices.Equal(toStrings(got), []string{"approval_classes"}) {
		t.Fatalf("details = %v", events[0])
	}
}

func toStrings(v any) []string {
	var out []string
	items, _ := v.([]any)
	for _, item := range items {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

func TestAnApprovalClassAsksForApprovalAndNothingElseDoes(t *testing.T) {
	p := Default()
	p.ApprovalClasses = []string{"write", "browser"}
	for _, class := range Classes() {
		d, err := p.Admit(Request{Kind: KindToolCall, Class: class})
		want := class == "write" || class == "browser"
		if err != nil || !d.Allowed || d.NeedsApproval != want || d.Reason != "" {
			t.Errorf("%s: %+v, %v", class, d, err)
		}
	}
	for _, req := range []Request{
		{Kind: KindModelUse, Model: "a/b", Source: SourceServer},
		{Kind: KindAllowAll},
		{Kind: KindSpaceAccess, Space: 1},
	} {
		if d, err := p.Admit(req); err != nil || !d.Allowed || d.NeedsApproval {
			t.Errorf("%s: %+v, %v", req.Kind, d, err)
		}
	}
}

func TestAnApprovalNeverGrantsWhatThePolicyDenies(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, withApprovals([]string{"write", "external"}, []string{"write", "browser"}))); err != nil {
		t.Fatal(err)
	}
	before := w.scalar(`SELECT count(*) FROM audit_events`)
	for class, want := range map[string]struct{ allowed, approval bool }{
		"write":    {false, false},
		"external": {false, false},
		"browser":  {true, true},
		"computer": {true, false},
	} {
		d, err := w.svc.Admit(ctx, Request{Workspace: w.ws, Kind: KindToolCall, Class: class})
		if err != nil || d.Allowed != want.allowed || d.NeedsApproval != want.approval {
			t.Errorf("%s: %+v, %v", class, d, err)
		}
		if class == "write" && d.Reason != ReasonToolClass {
			t.Errorf("a class both denied and approved: %+v", d)
		}
	}
	if got := w.scalar(`SELECT count(*) FROM audit_events`); got != before {
		t.Fatalf("admitting wrote %d events", got-before)
	}
}

func TestAWorkspaceWithNoPolicyAsksForNoApproval(t *testing.T) {
	w := newWorld(t)
	for _, class := range Classes() {
		d, err := w.svc.Admit(context.Background(), Request{Workspace: w.ws, Kind: KindToolCall, Class: class})
		if err != nil || !d.Allowed || d.NeedsApproval {
			t.Errorf("%s: %+v, %v", class, d, err)
		}
	}
}
