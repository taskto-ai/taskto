package agenttools

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
)

func surfaceOf(c Caller) Surface {
	if c.Assistant != nil {
		return SurfaceAssistant
	}
	return SurfaceAgent
}

func toolDenied(class Class) *Refusal {
	return &Refusal{
		Status:  http.StatusForbidden,
		Code:    apierr.CodeAgentToolDenied,
		Message: "this workspace's agent policy doesn't allow " + string(class) + " tools",
		Params:  apierr.Params{"class": string(class)},
	}
}

func approvalUnavailable(class Class) *Refusal {
	return &Refusal{
		Status:  http.StatusForbidden,
		Code:    apierr.CodeAgentApprovalUnavailable,
		Message: "the owner's approval is required for " + string(class) + " tools here, which this way of calling them can't ask for",
		Params:  apierr.Params{"class": string(class)},
	}
}

func spaceDenied() *Refusal {
	return &Refusal{
		Status:  http.StatusForbidden,
		Code:    apierr.CodeAgentSpaceDenied,
		Message: "this workspace's agent policy doesn't allow agents to use this space",
	}
}

func (s *Service) admitSpace(ctx context.Context, c Caller, spaceID int64) error {
	gate := s.o.Policy
	if gate == nil {
		return fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	d, err := gate.Admit(ctx, agentpolicy.Request{Workspace: c.Workspace, Kind: agentpolicy.KindSpaceAccess, Space: spaceID})
	if err != nil {
		return fmt.Errorf("reading the agent policy: %w", err)
	}
	if !d.Allowed {
		agentpolicy.Refused(ctx, gate, c.Workspace, c.User, d.Reason)
		return spaceDenied()
	}
	return nil
}

func (s *Service) readableSpaces(ctx context.Context, c Caller) ([]access.Space, error) {
	spaces, err := s.o.Access.Readable(ctx, c.User, c.Workspace)
	if err != nil {
		return nil, err
	}
	gate := s.o.Policy
	if gate == nil {
		return nil, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	denied, err := gate.DeniedSpaces(ctx, c.Workspace)
	if err != nil {
		return nil, fmt.Errorf("reading the agent policy: %w", err)
	}
	if len(denied) == 0 {
		return spaces, nil
	}
	allowed := make([]access.Space, 0, len(spaces))
	for _, sp := range spaces {
		if sp.Kind == access.Shared && slices.Contains(denied, sp.ID) {
			continue
		}
		allowed = append(allowed, sp)
	}
	if len(allowed) < len(spaces) {
		agentpolicy.Refused(ctx, gate, c.Workspace, c.User, agentpolicy.ReasonSpace)
	}
	return allowed, nil
}

func (s *Service) AdmitClass(ctx context.Context, workspace, user int64, class Class) error {
	return AdmitToolClass(ctx, s.o.Policy, workspace, user, class, false)
}

func AdmitToolClass(ctx context.Context, gate agentpolicy.Gate, workspace, user int64, class Class, noApproval bool) error {
	needs, err := admitClass(ctx, gate, workspace, user, class, noApproval)
	if err != nil {
		return err
	}
	if needs {
		return approvalUnavailable(class)
	}
	return nil
}

func AdmitToolClassAsking(ctx context.Context, gate agentpolicy.Gate, workspace, user int64, class Class, noApproval bool) (bool, error) {
	return admitClass(ctx, gate, workspace, user, class, noApproval)
}

func ApprovalAsked(class Class, browser bool) []string {
	var names []string
	for _, d := range Definitions() {
		if d.Class == class && !d.NoApproval && d.Offered(browser, false) {
			names = append(names, d.Name)
		}
	}
	return names
}

func admitClass(ctx context.Context, gate agentpolicy.Gate, workspace, user int64, class Class, noApproval bool) (bool, error) {
	if gate == nil {
		return false, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	d, err := gate.Admit(ctx, agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindToolCall, Class: string(class)})
	if err != nil {
		return false, fmt.Errorf("reading the agent policy: %w", err)
	}
	if !d.Allowed {
		agentpolicy.Refused(ctx, gate, workspace, user, d.Reason)
		return false, toolDenied(class)
	}
	return d.NeedsApproval && !noApproval, nil
}

func noApproval(name string) bool {
	for _, d := range Definitions() {
		if d.Name == name {
			return d.NoApproval
		}
	}
	return false
}

func (s *Service) admitTool(ctx context.Context, c Caller, name string) (Class, bool, error) {
	class, ok := ClassOf(surfaceOf(c), name)
	if !ok {
		return "", false, &Refusal{Status: http.StatusNotFound, Message: "unknown tool"}
	}
	exempt := noApproval(name)
	needs, err := admitClass(ctx, s.o.Policy, c.Workspace, c.User, class, exempt)
	if err != nil {
		return class, false, err
	}
	if !needs && !exempt {
		if needs, err = s.asksAfterAccountContent(ctx, c, name, class); err != nil {
			return class, false, err
		}
	}
	asked := needs || (c.CLITurn && !exempt && slices.Contains(c.TurnAsked, class))
	return class, asked && (!c.OnComputer || !c.Approved), nil
}

func (s *Service) DeniedClasses(ctx context.Context, workspace int64) ([]Class, error) {
	if s.o.Policy == nil {
		return nil, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	denied, err := s.o.Policy.DeniedToolClasses(ctx, workspace)
	if err != nil {
		return nil, fmt.Errorf("reading the agent policy: %w", err)
	}
	classes := make([]Class, 0, len(denied))
	for _, class := range denied {
		classes = append(classes, Class(class))
	}
	return classes, nil
}

func budgetRefusal(exceeded *budgets.ExceededError) error {
	return errInvalid(string(apierr.CodeBudgetExceeded) + ": the monthly AI spending limit of " + exceeded.Cap + " " + exceeded.Currency + " is reached; it resets on " + exceeded.Resets)
}

func policyRefusal(denied *agentpolicy.DeniedError) error {
	return errInvalid(string(apierr.CodeAgentPolicyModelDenied) + ": the workspace's agent policy doesn't allow that model (" + string(denied.Reason) + ")")
}
