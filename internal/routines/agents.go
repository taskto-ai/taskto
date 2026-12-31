package routines

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

const (
	CodingReady        = "ready"
	CodingNoWorker     = "no_worker"
	CodingSharedOnly   = "shared_only"
	CodingDenied       = "policy"
	CodingNotConnected = "not_connected"
)

var codingNames = map[string]string{"claude": "Claude Code", "codex": "Codex"}

var codingCLIs = []string{"claude", "codex"}

type CodingModels func(cli string) []string

type CodingLogins func(ctx context.Context, tx *sql.Tx, workspace, user int64) (own bool, accounts []conversations.ChildAccount, err error)

func (s *Service) SetCodingLogins(logins CodingLogins, models CodingModels) {
	s.logins, s.codingModels = logins, models
}

type CodingAccount struct {
	Account string `json:"account"`
	Label   string `json:"label"`
	Number  int    `json:"number"`
}

type CodingAgent struct {
	CLI      string          `json:"cli"`
	State    string          `json:"state"`
	Reason   string          `json:"reason"`
	Models   []string        `json:"models" apitypes:"nonnull"`
	Accounts []CodingAccount `json:"accounts" apitypes:"nonnull"`
}

type CodingAgentList struct {
	Agents []CodingAgent `json:"agents" apitypes:"nonnull"`
}

func IsCodingAgent(cli string) bool { return slices.Contains(codingCLIs, cli) }

func (r Routine) proposed() bool {
	cli, ok := strings.CutPrefix(r.Model.Provider, providers.CLIProviderPrefix)
	return ok && r.PausedAt != nil && r.Model.Account == "" && IsCodingAgent(cli)
}

func (s *Service) CodingAgents(ctx context.Context, workspace, user int64) (CodingAgentList, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CodingAgentList{}, err
	}
	defer func() { _ = tx.Rollback() }()
	agents, err := s.codingAgents(ctx, tx, workspace, user)
	return CodingAgentList{Agents: agents}, err
}

func (s *Service) codingAgents(ctx context.Context, tx *sql.Tx, workspace, user int64) ([]CodingAgent, error) {
	out := make([]CodingAgent, 0, len(codingCLIs))
	for _, cli := range codingCLIs {
		out = append(out, CodingAgent{CLI: cli, State: CodingNoWorker, Models: []string{}, Accounts: []CodingAccount{}})
	}
	if s.login == nil || s.logins == nil || s.codingModels == nil {
		return out, nil
	}
	own, accounts, err := s.logins(ctx, tx, workspace, user)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if !own {
			out[i].State = CodingSharedOnly
			continue
		}
		if err := s.describeAgent(ctx, tx, workspace, user, &out[i], accounts); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) describeAgent(ctx context.Context, tx *sql.Tx, workspace, user int64, a *CodingAgent, accounts []conversations.ChildAccount) error {
	for _, account := range accounts {
		if account.CLI == a.CLI {
			a.Accounts = append(a.Accounts, CodingAccount{Account: account.Account, Label: account.Label, Number: account.Number})
		}
	}
	for _, model := range s.codingModels(a.CLI) {
		err := s.admitCoding(ctx, tx, workspace, user, Model{Provider: providers.CLIProviderPrefix + a.CLI, ModelID: model})
		if denied, ok := agentpolicy.AsDenied(err); ok {
			a.Reason = string(denied.Reason)
			continue
		}
		if err != nil {
			return err
		}
		a.Models = append(a.Models, model)
	}
	switch {
	case len(a.Accounts) > 0 && len(a.Models) > 0:
		a.State, a.Reason = CodingReady, ""
	case len(a.Accounts) == 0 && len(a.Models) > 0:
		a.State, a.Reason, a.Models = CodingNotConnected, "", []string{}
	default:
		a.State, a.Accounts = CodingDenied, []CodingAccount{}
	}
	return nil
}

func (s *Service) admitCoding(ctx context.Context, tx *sql.Tx, workspace, owner int64, m Model) error {
	if s.policy == nil {
		return agentpolicy.ErrNoPolicy
	}
	policy := agentpolicy.On(s.policy, tx)
	if err := agentpolicy.CheckModel(ctx, policy, owner, workspace, agentpolicy.SourcePersonalCLI, m.Provider, m.ModelID); err != nil {
		return err
	}
	decision, err := policy.Admit(ctx, agentpolicy.Request{Workspace: workspace, User: owner, Kind: agentpolicy.KindToolCall, Class: "external"})
	if err != nil {
		return err
	}
	if !decision.Allowed {
		return &agentpolicy.DeniedError{Reason: decision.Reason}
	}
	return nil
}

type Proposal struct {
	Input
	CLI string
}

func (s *Service) Propose(ctx context.Context, workspace, user int64, p Proposal) (Routine, error) {
	if !IsCodingAgent(p.CLI) {
		return Routine{}, ErrModelCLI
	}
	model := Model{Provider: providers.CLIProviderPrefix + p.CLI, ModelID: p.Model.ModelID}
	p.Model = Model{}
	return s.create(ctx, workspace, user, p.Input, true, &model)
}

func (s *Service) proposedModel(ctx context.Context, tx *sql.Tx, workspace, user int64, m Model) (Model, error) {
	agents, err := s.codingAgents(ctx, tx, workspace, user)
	if err != nil {
		return Model{}, err
	}
	i := slices.IndexFunc(agents, func(a CodingAgent) bool { return providers.CLIProviderPrefix+a.CLI == m.Provider })
	a := agents[i]
	switch {
	case a.State != CodingReady:
		return Model{}, unavailable(a.CLI, a.State)
	case m.ModelID == "":
		m.ModelID = a.Models[0]
	case !slices.Contains(a.Models, m.ModelID):
		return Model{}, unavailable(a.CLI, CodingDenied)
	}
	return m, nil
}

var unavailableWhy = map[string]string{
	CodingNoWorker:     "this server doesn't run coding agents in its worker container",
	CodingSharedOnly:   "this workspace lets its members use only its shared accounts, and a routine needs the person's own",
	CodingDenied:       "the workspace's agent policy doesn't allow it",
	CodingNotConnected: "the person has no account of it connected on this server (one on their own computer or a shared one can't run routines)",
}

func unavailable(cli, state string) error {
	return apierr.New(http.StatusConflict, apierr.CodeRoutineCodingUnavailable,
		"a routine can't run on "+codingNames[cli]+": "+unavailableWhy[state], apierr.Params{"cli": cli, "reason": state})
}

func (s *Service) handleCodingAgents(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	list, err := s.CodingAgents(r.Context(), workspace, user)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}
