package providers

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
)

const (
	ScopeComputer Scope = "computer"

	ReasonComputerOffline Reason = "computer_offline"
	ReasonComputerPaused  Reason = "computer_paused"
	ReasonComputerUnsafe  Reason = "computer_unsafe"

	sidecarComputerName = "Own computer"
)

type Computer struct {
	Node    int64
	User    int64
	Name    string
	Program string
	Online  bool
	Paused  bool
	Unsafe  bool
	Models  []ModelChoice
}

type Computers interface {
	ComputersWithModels(ctx context.Context, user, workspace int64) ([]Computer, error)
	AllComputersWithModels(ctx context.Context) ([]Computer, error)
}

var computerProviderRe = regexp.MustCompile(`^u([1-9][0-9]*)-_computer([1-9][0-9]*)$`)

func ComputerProvider(user, node int64) string {
	return providerID(ScopeUser, user, "_computer"+strconv.FormatInt(node, 10))
}

func ParseComputer(provider string) (user, node int64, ok bool) {
	m := computerProviderRe.FindStringSubmatch(provider)
	if m == nil {
		return 0, 0, false
	}
	user, errUser := strconv.ParseInt(m[1], 10, 64)
	node, errNode := strconv.ParseInt(m[2], 10, 64)
	return user, node, errUser == nil && errNode == nil
}

func IsComputer(provider string) bool { return computerProviderRe.MatchString(provider) }

func (c Computer) choice() Choice {
	return Choice{Provider: ComputerProvider(c.User, c.Node), Name: c.Name, Scope: ScopeComputer, Program: c.Program, Models: c.Models}.With(func(ModelChoice) Verdict { return c.verdict() })
}

func (c Computer) verdict() Verdict {
	switch {
	case !c.Online:
		return Verdict{State: StateUnavailable, Reason: ReasonComputerOffline}
	case c.Paused:
		return Verdict{State: StateUnavailable, Reason: ReasonComputerPaused}
	case c.Unsafe:
		return Verdict{State: StateUnavailable, Reason: ReasonComputerUnsafe}
	}
	return Ready
}

func (s *Service) SetComputers(c Computers) { s.computers = c }

func (s *Service) computerChoices(ctx context.Context, workspace, user int64) ([]Choice, error) {
	if s.computers == nil {
		return nil, nil
	}
	list, err := s.computers.ComputersWithModels(ctx, user, workspace)
	if err != nil {
		return nil, err
	}
	out := make([]Choice, len(list))
	for i, c := range list {
		out[i] = c.choice()
	}
	return out, nil
}

type sidecarComputer struct {
	ID     string                 `json:"id"`
	Kind   string                 `json:"kind"`
	Name   string                 `json:"name"`
	Models []sidecarComputerModel `json:"models"`
}

type sidecarComputerModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextWindow int64  `json:"contextWindow,omitempty"`
	Images        bool   `json:"images"`
	Tools         bool   `json:"tools"`
}

func (f *Feed) computerEntries(ctx context.Context) ([]json.RawMessage, error) {
	if f.computers == nil {
		return nil, nil
	}
	list, err := f.computers.AllComputersWithModels(ctx)
	if err != nil {
		return nil, err
	}
	var out []json.RawMessage
	for _, c := range list {
		if len(c.Models) == 0 {
			continue
		}
		entry := sidecarComputer{ID: ComputerProvider(c.User, c.Node), Kind: "computer", Name: sidecarComputerName}
		for _, m := range c.Models {
			entry.Models = append(entry.Models, sidecarComputerModel{ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow, Images: m.Images, Tools: m.ToolsOff == ""})
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}
