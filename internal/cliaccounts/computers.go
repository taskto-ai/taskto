package cliaccounts

import (
	"context"
	"net/http"
	"sync"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
)

const (
	blockedOff       = "off"
	blockedWorkspace = "workspace_off"
	blockedShared    = "shared_only"
	blockedPolicy    = "policy"

	computerReady      = "ready"
	computerWaiting    = "waiting"
	computerNotHere    = "not_here"
	computerOffline    = "offline"
	computerPaused     = "paused"
	computerUnsafe     = "unsafe"
	computerUnanswered = "unanswered"

	agentConnected    = "connected"
	agentReconnect    = "reconnect"
	agentSignedIn     = "signed_in"
	agentSignedOut    = "signed_out"
	agentNotInstalled = "not_installed"
	agentNotAllowed   = "not_allowed"
	agentNoRoom       = "no_room"
	agentUnknown      = "unknown"

	probeTTL  = 30 * time.Second
	probeWait = 5 * time.Second
)

type ComputerAgents struct {
	Blocked   string          `json:"blocked"`
	Computers []AgentComputer `json:"computers" apitypes:"nonnull"`
}

type AgentComputer struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	State      string          `json:"state"`
	Restricted bool            `json:"restricted"`
	Agents     []ComputerAgent `json:"agents" apitypes:"nonnull"`
}

type ComputerAgent struct {
	CLI       cliworker.CLI `json:"cli"`
	Name      string        `json:"name"`
	State     string        `json:"state"`
	Account   string        `json:"account"`
	Slot      int           `json:"slot"`
	Label     string        `json:"label"`
	Selection string        `json:"selection"`
	Model     string        `json:"model"`
}

type NodeHolds interface {
	Holding(ctx context.Context, user, node int64) (paused, refuses bool, err error)
}

type probeKey struct {
	node int64
	ref  ref
}

type probe struct {
	at       time.Time
	signedIn bool
}

func (s *Service) handleComputerAgents(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.BearerToken(r); ok {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
		return
	}
	out, err := s.computerAgents(r.Context(), caller(r), workspaceOf(r), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) computerAgents(ctx context.Context, user, workspace int64, fresh bool) (ComputerAgents, error) {
	out := ComputerAgents{Computers: []AgentComputer{}}
	var err error
	if out.Blocked, err = s.computersBlocked(ctx, user, workspace); err != nil || out.Blocked != "" {
		return out, err
	}
	if out.Computers, err = s.computersOf(ctx, user, workspace); err != nil {
		return out, err
	}
	rows, err := s.own(ctx, user, "")
	if err != nil {
		return out, err
	}
	models := map[cliworker.CLI]string{}
	for _, cli := range cliworker.CLIs {
		models[cli] = s.firstPermitted(ctx, user, workspace, cli)
	}
	var wg sync.WaitGroup
	for i := range out.Computers {
		wg.Go(func() { s.describeComputer(ctx, user, &out.Computers[i], rows, models, fresh) })
	}
	wg.Wait()
	return out, ctx.Err()
}

func (s *Service) computersBlocked(ctx context.Context, user, workspace int64) (string, error) {
	if s.mode == Off || s.nodes == nil {
		return blockedOff, nil
	}
	if s.policy == nil {
		return "", agentpolicy.ErrNoPolicy
	}
	var allowed bool
	if err := s.db.QueryRowContext(ctx, `SELECT nodes = 'allowed' FROM workspaces WHERE id = ?`, workspace).Scan(&allowed); err != nil {
		return "", err
	}
	if !allowed {
		return blockedWorkspace, nil
	}
	mode, err := s.modeOf(ctx, workspace, user)
	if err != nil {
		return "", err
	}
	if !mode.usesOwn() {
		return blockedShared, nil
	}
	external, err := s.policy.Admit(ctx, agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindToolCall, Class: string(agenttools.ClassExternal)})
	if err != nil {
		return "", err
	}
	if !external.Allowed {
		return blockedPolicy, nil
	}
	return "", nil
}

func (s *Service) computersOf(ctx context.Context, user, workspace int64) ([]AgentComputer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.id, n.name, n.confirmed_at IS NOT NULL,
		EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id = n.id AND w.user_id = n.user_id AND w.workspace_id = ?)
		`+nodeJoin+`n.user_id = ? AND n.removed_at IS NULL AND (n.confirmed_at IS NOT NULL OR n.expires_at > ?) ORDER BY n.id`,
		workspace, user, s.clock().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentComputer{}
	for rows.Next() {
		c := AgentComputer{State: computerReady, Agents: []ComputerAgent{}}
		var confirmed, here bool
		if err := rows.Scan(&c.ID, &c.Name, &confirmed, &here); err != nil {
			return nil, err
		}
		switch {
		case !confirmed:
			c.State = computerWaiting
		case !here:
			c.State = computerNotHere
		case !s.nodeOnline(c.ID):
			c.State = computerOffline
		default:
			c.Restricted = s.nodeAsksAlways(c.ID)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) firstPermitted(ctx context.Context, user, workspace int64, cli cliworker.CLI) string {
	for _, model := range Models[cli] {
		if s.permits(ctx, user, workspace, choice{row: row{ref: ref{cli: cli}}}, cli, model) {
			return model
		}
	}
	return ""
}

func (s *Service) describeComputer(ctx context.Context, user int64, c *AgentComputer, rows []row, models map[cliworker.CLI]string, fresh bool) {
	var installed map[cliworker.CLI]cliworker.NodeCLI
	if c.State == computerReady {
		c.State, installed = s.askComputer(ctx, user, c.ID, fresh)
	}
	if c.State == computerWaiting || c.State == computerNotHere {
		return
	}
	for _, cli := range cliworker.CLIs {
		if !cli.OnComputer() {
			continue
		}
		c.Agents = append(c.Agents, s.agentsOf(user, c.ID, cli, rows, models[cli])...)
	}
	var wg sync.WaitGroup
	for i := range c.Agents {
		a := &c.Agents[i]
		switch {
		case a.State == agentNotAllowed || c.State != computerReady:
		case !installed[a.CLI].Found:
			a.State, a.Selection = agentNotInstalled, ""
		case a.State == agentUnknown:
			wg.Go(func() { a.State = s.probeAgent(ctx, user, c.ID, *a, fresh) })
		}
	}
	wg.Wait()
}

func (s *Service) askComputer(ctx context.Context, user, node int64, fresh bool) (string, map[cliworker.CLI]cliworker.NodeCLI) {
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	var installed map[cliworker.CLI]cliworker.NodeCLI
	var paused, refuses bool
	var healthErr, holdErr error
	var wg sync.WaitGroup
	wg.Go(func() { installed, healthErr = nodeLogins{s: s, node: node}.installed(ctx, user, fresh) })
	if holds, ok := s.nodes.(NodeHolds); ok {
		wg.Go(func() { paused, refuses, holdErr = holds.Holding(ctx, user, node) })
	}
	wg.Wait()
	switch {
	case !s.nodeOnline(node):
		return computerOffline, nil
	case paused:
		return computerPaused, nil
	case refuses:
		return computerUnsafe, nil
	case healthErr != nil || holdErr != nil:
		return computerUnanswered, nil
	}
	return computerReady, installed
}

func (s *Service) agentsOf(user, node int64, cli cliworker.CLI, rows []row, model string) []ComputerAgent {
	var out []ComputerAgent
	for _, r := range rows {
		if r.node != node || r.ref.cli != cli {
			continue
		}
		a := agentAt(r.ref, model)
		a.Label = r.label
		if a.State != agentNotAllowed {
			a.State, a.Selection = agentReconnect, r.selection()
			if r.state == Connected {
				a.State = agentConnected
			}
		}
		out = append(out, a)
	}
	if len(out) > 0 {
		return out
	}
	free, ok := s.freeRef(user, node, cli, rows)
	a := agentAt(free, model)
	if !ok {
		a.State, a.Account, a.Slot = agentNoRoom, "", 0
	}
	return []ComputerAgent{a}
}

func agentAt(a ref, model string) ComputerAgent {
	out := ComputerAgent{CLI: a.cli, Name: a.cli.Name(), State: agentUnknown, Account: a.handle(), Slot: a.number(), Model: model}
	if model == "" {
		out.State = agentNotAllowed
	}
	return out
}

func (s *Service) freeRef(user, node int64, cli cliworker.CLI, rows []row) (ref, bool) {
	taken := map[ref]bool{}
	for _, r := range rows {
		taken[r.ref] = true
	}
	free, found := ref{cli: cli}, false
	for n := 1; n <= maxSlot; n++ {
		a := refOf(cli, n)
		if taken[a] {
			continue
		}
		switch s.pinOf(watchKey{user, a}).node {
		case node:
			return a, true
		case 0:
			if !found {
				free, found = a, true
			}
		}
	}
	return free, found
}

func (s *Service) probeAgent(ctx context.Context, user, node int64, a ComputerAgent, fresh bool) string {
	account := refOf(a.CLI, a.Slot)
	key := probeKey{node: node, ref: account}
	s.mu.Lock()
	known, ok := s.probes[key]
	s.mu.Unlock()
	if !ok || fresh || s.clock().Sub(known.at) >= probeTTL {
		ctx, cancel := context.WithTimeout(ctx, probeWait)
		defer cancel()
		st, err := nodeLogins{s: s, node: node}.statusIn(ctx, user, a.CLI, account.slot)
		if err != nil {
			return agentUnknown
		}
		known = probe{at: s.clock(), signedIn: st.LoggedIn}
		s.mu.Lock()
		s.probes[key] = known
		s.mu.Unlock()
	}
	if known.signedIn {
		return agentSignedIn
	}
	return agentSignedOut
}
