package providers

import (
	"context"
	"slices"
)

type State string

const (
	StateReady       State = "ready"
	StateNeedsSetup  State = "needs_setup"
	StateUnavailable State = "unavailable"
)

type Reason string

const (
	ReasonNoModels        Reason = "no_models"
	ReasonCLIOff          Reason = "cli_off"
	ReasonCLINoBoundary   Reason = "cli_no_boundary"
	ReasonCLINotInstalled Reason = "cli_not_installed"
	ReasonCLINotConnected Reason = "cli_not_connected"
	ReasonCLIReconnect    Reason = "cli_reconnect"
	ReasonCLISharedNone   Reason = "cli_shared_none"
	ReasonCLISharedBroken Reason = "cli_shared_unusable"
	ReasonCLIModelPinned  Reason = "cli_model_pinned"
	ReasonCLIElsewhere    Reason = "cli_elsewhere"
	ReasonCLIComputerDown Reason = "cli_computer_offline"
)

type Verdict struct {
	State  State
	Reason Reason
}

var Ready = Verdict{State: StateReady}

func (v Verdict) Runs() bool { return v.State == StateReady }

type Readiness func(ctx context.Context, workspace, user int64, choices []Choice) ([]Choice, error)

type DefaultModel struct {
	Provider string `json:"provider"`
	ModelID  string `json:"model_id"`
}

type ModelsReply struct {
	Providers []Choice      `json:"providers"`
	Default   *DefaultModel `json:"default"`

	PolicyLeavesNone bool `json:"policy_leaves_none"`
}

type Filter func(ctx context.Context, workspace, user int64, choices []Choice) ([]Choice, error)

func (s *Service) SetReadiness(r Readiness) { s.readiness = r }

func (s *Service) SetFilter(f Filter) { s.filter = f }

func (s *Service) Models(ctx context.Context, workspace, user int64) (ModelsReply, error) {
	choices, err := s.Choices(ctx, workspace, user)
	if err != nil {
		return ModelsReply{}, err
	}
	offered := countModels(choices)
	if s.filter != nil {
		if choices, err = s.filter(ctx, workspace, user, choices); err != nil {
			return ModelsReply{}, err
		}
	}
	refused := countModels(choices) < offered
	var cli []Choice
	for _, c := range choices {
		if c.Scope == ScopeCLI {
			cli = append(cli, c)
		}
	}
	if len(cli) > 0 {
		if cli, err = s.judgeCLI(ctx, workspace, user, cli); err != nil {
			return ModelsReply{}, err
		}
	}
	next := 0
	for i, c := range choices {
		if c.Scope == ScopeCLI {
			choices[i], next = cli[next], next+1
		} else if c.Scope != ScopeComputer {
			choices[i] = Judge(c)
		}
	}
	runnable := RunnableOf(choices)
	return ModelsReply{
		Providers:        choices,
		Default:          DefaultOf(runnable),
		PolicyLeavesNone: refused && len(runnable) == 0,
	}, nil
}

type Reach string

const (
	ReachNone       Reach = "none"
	ReachFreeModels Reach = "free_models"
	ReachConnected  Reach = "connected"
)

func reachOf(runnable []Choice) Reach {
	if slices.ContainsFunc(runnable, func(c Choice) bool { return c.Via != ViaFreeModels }) {
		return ReachConnected
	}
	if len(runnable) > 0 {
		return ReachFreeModels
	}
	return ReachNone
}

func countModels(choices []Choice) int {
	n := 0
	for _, c := range choices {
		n += len(c.Models) + len(c.Listed)
	}
	return n
}

func (s *Service) Reach(ctx context.Context, workspace, user int64) (Reach, error) {
	reply, err := s.Models(ctx, workspace, user)
	if err != nil {
		return ReachNone, err
	}
	return reachOf(RunnableOf(reply.Providers)), nil
}

func (s *Service) judgeCLI(ctx context.Context, workspace, user int64, choices []Choice) ([]Choice, error) {
	if s.readiness != nil {
		return s.readiness(ctx, workspace, user, choices)
	}
	out := make([]Choice, len(choices))
	for i, c := range choices {
		out[i] = c.With(func(ModelChoice) Verdict { return Verdict{State: StateUnavailable, Reason: ReasonCLIOff} })
	}
	return out, nil
}

func Judge(c Choice) Choice {
	v := Ready
	if len(c.Models)+len(c.Listed) == 0 {
		v = Verdict{State: StateUnavailable, Reason: ReasonNoModels}
	}
	return c.With(func(ModelChoice) Verdict { return v })
}

func (c Choice) With(verdict func(ModelChoice) Verdict) Choice {
	label := func(list []ModelChoice) []ModelChoice {
		if list == nil {
			return nil
		}
		out := make([]ModelChoice, len(list))
		for i, m := range list {
			v := verdict(m)
			m.State, m.Reason = v.State, v.Reason
			out[i] = m
		}
		return out
	}
	c.Models, c.Listed = label(c.Models), label(c.Listed)
	c.State, c.Reason = rollUp(c)
	return c
}

func rollUp(c Choice) (State, Reason) {
	var worst ModelChoice
	for _, list := range [][]ModelChoice{c.Models, c.Listed} {
		for _, m := range list {
			switch {
			case m.State == StateReady:
				return StateReady, ""
			case worst.State == "" || m.State == StateNeedsSetup && worst.State != StateNeedsSetup:
				worst = m
			}
		}
	}
	if worst.State == "" {
		return StateUnavailable, ReasonNoModels
	}
	return worst.State, worst.Reason
}

func RunnableOf(choices []Choice) []Choice {
	out := make([]Choice, 0, len(choices))
	for _, c := range choices {
		if c.State != StateReady {
			continue
		}
		c.Models, c.Listed = readyOnly(c.Models), readyOnly(c.Listed)
		out = append(out, c)
	}
	return out
}

func readyOnly(list []ModelChoice) []ModelChoice {
	out := make([]ModelChoice, 0, len(list))
	for _, m := range list {
		if m.State == StateReady {
			out = append(out, m)
		}
	}
	return out
}

const (
	rankFirst = iota
	rankAccount
	rankFreeModels
	rankConsent
	rankNever
)

func rankOf(c Choice) int {
	switch {
	case len(c.Models) == 0 || c.Scope == ScopeComputer:
		return rankNever
	case c.Via == ViaFreeModels:
		return rankFreeModels
	case c.Via == ViaConsent:
		return rankConsent
	case c.Scope == ScopeInstance || c.Scope == ScopeCLI:
		return rankFirst
	}
	return rankAccount
}

func OffersFirst(c Choice) bool { return rankOf(c) == rankFirst }

func DefaultOf(choices []Choice) *DefaultModel {
	best := rankNever
	var first *DefaultModel
	for _, c := range choices {
		if rank := rankOf(c); rank < best {
			best, first = rank, &DefaultModel{Provider: c.Provider, ModelID: c.Models[0].ID}
		}
	}
	return first
}
