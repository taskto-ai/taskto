package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	errAgentChanged     = errors.New("agent_changed")
	errAgentBusy        = errors.New("agent_busy")
	errAgentMissing     = errors.New("agent_missing")
	errAgentUnread      = errors.New("agent_unread")
	errAgentFailed      = errors.New("agent_failed")
	errAgentSignIn      = errors.New("agent_sign_in")
	errAgentCancelled   = errors.New("agent_cancelled")
	errAgentOffersNone  = errors.New("agent_offers_none")
	errAgentUnreachable = errors.New("agent_unreachable")
)

const (
	agentAnswerWait = 45 * time.Second
	agentSignInWait = 10 * time.Minute
)

type agentState string

const (
	agentMissing    agentState = "missing"
	agentScript     agentState = "script"
	agentUnread     agentState = "unread"
	agentAbsent     agentState = "absent"
	agentElsewhere  agentState = "elsewhere"
	agentAdded      agentState = "added"
	agentSignedOut  agentState = "signed_out"
	agentSignedIn   agentState = "signed_in"
	agentEntry                 = "taskto"
	agentEntryRoute            = "/mcp"
)

type Agent struct {
	Agent   string     `json:"agent"`
	State   agentState `json:"state"`
	Found   string     `json:"found"`
	Mark    string     `json:"mark"`
	File    string     `json:"file"`
	Connect []string   `json:"connect"`
	Remove  []string   `json:"remove"`
}

type Agents struct {
	Server string     `json:"server"`
	Offer  agentOffer `json:"offer"`
	Agents []Agent    `json:"agents"`
}

type agentTools struct {
	dirs    []string
	offers  func(server string) agentOffer
	working sync.Mutex

	mu     sync.Mutex
	cancel context.CancelFunc
}

func (a *agentTools) searchDirs() []string {
	if a.dirs != nil {
		return a.dirs
	}
	return agentDirs()
}

func (a *agentTools) offer(server string) agentOffer {
	if a.offers != nil {
		return a.offers(server)
	}
	return agentsOffered(server)
}

func (a *agentTools) begin() (context.Context, func(), error) {
	if !a.working.TryLock() {
		return nil, nil, errAgentBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentSignInWait)
	a.mu.Lock()
	a.cancel = cancel
	a.mu.Unlock()
	return ctx, func() {
		a.mu.Lock()
		a.cancel = nil
		a.mu.Unlock()
		cancel()
		a.working.Unlock()
	}, nil
}

func (a *agentTools) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

func (p *Panel) Agents() (Agents, error) {
	server := p.Overview().Server
	view := Agents{Server: server, Offer: offersNoServer, Agents: make([]Agent, len(agentKinds))}
	var asking sync.WaitGroup
	if server != "" {
		asking.Go(func() { view.Offer = p.agents.offer(server) })
	}
	for i, kind := range agentKinds {
		asking.Go(func() { view.Agents[i] = p.lookAt(kind, server) })
	}
	asking.Wait()
	return view, nil
}

func (p *Panel) lookAt(kind agentKind, server string) Agent {
	seen := Agent{Agent: kind.name, File: kind.file(), Connect: []string{}, Remove: []string{}}
	program, state := findAgent(kind.name, p.agents.searchDirs())
	if state != "" {
		seen.State = state
		return seen
	}
	at, err := p.agentAt(program)
	if err != nil {
		seen.State = agentUnread
		return seen
	}
	entry, err := kind.look(context.Background(), at)
	if err != nil {
		seen.State = agentUnread
		return seen
	}
	address := agentAddress(server)
	seen.State, seen.Found, seen.Mark = entry.stateFor(address), entry.shown, entry.mark
	if server != "" {
		seen.Connect = at.lines(kind.connect(entry, address))
	}
	if entry.pointsTo(address) {
		seen.Remove = at.lines(kind.remove)
	}
	return seen
}

func agentAddress(server string) string {
	if server == "" {
		return ""
	}
	return server + agentEntryRoute
}

func (p *Panel) agentAt(program string) (agentProgram, error) {
	dir := filepath.Join(filepath.Dir(p.settings.path), "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return agentProgram{}, err
	}
	return agentProgram{path: program, dir: dir, env: agentEnvironment(os.Environ(), program, p.agents.searchDirs())}, nil
}

func (p *Panel) agentShown(ctx context.Context, name, server, mark string) (agentKind, agentProgram, agentFound, error) {
	kind, known := agentNamed(name)
	if !known {
		return kind, agentProgram{}, agentFound{}, errAgentMissing
	}
	if origin, err := serverOrigin(server); err != nil || origin != server || p.Overview().Server != server {
		return kind, agentProgram{}, agentFound{}, errAgentChanged
	}
	program, state := findAgent(kind.name, p.agents.searchDirs())
	if state != "" {
		return kind, agentProgram{}, agentFound{}, errAgentMissing
	}
	at, err := p.agentAt(program)
	if err != nil {
		return kind, at, agentFound{}, errAgentUnread
	}
	entry, err := kind.look(ctx, at)
	if err != nil {
		return kind, at, entry, errAgentUnread
	}
	if entry.mark != mark {
		return kind, at, entry, errAgentChanged
	}
	return kind, at, entry, nil
}

func (p *Panel) ConnectAgent(name, server, mark string) error {
	ctx, done, err := p.agents.begin()
	if err != nil {
		return err
	}
	defer done()
	kind, at, entry, err := p.agentShown(ctx, name, server, mark)
	if err != nil {
		return err
	}
	switch p.agents.offer(server) {
	case offersAgents:
	case offersUnreachable:
		return errAgentUnreachable
	default:
		return errAgentOffersNone
	}
	address := agentAddress(server)
	for _, step := range kind.connect(entry, address) {
		if at.do(ctx, step) != nil && !step.optional {
			return p.connectFailure(ctx, kind, at, address)
		}
	}
	now, err := kind.look(ctx, at)
	if err != nil {
		return errAgentUnread
	}
	if !now.pointsTo(address) {
		return errAgentFailed
	}
	if now.login == loginMissing {
		return errAgentSignIn
	}
	return nil
}

func (p *Panel) connectFailure(ctx context.Context, kind agentKind, at agentProgram, address string) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return errAgentCancelled
	}
	now, err := kind.look(context.WithoutCancel(ctx), at)
	if err == nil && now.pointsTo(address) {
		return errAgentSignIn
	}
	return errAgentFailed
}

func (p *Panel) RemoveAgent(name, server, mark string) error {
	ctx, done, err := p.agents.begin()
	if err != nil {
		return err
	}
	defer done()
	kind, at, entry, err := p.agentShown(ctx, name, server, mark)
	if err != nil {
		return err
	}
	if !entry.pointsTo(agentAddress(server)) {
		return errAgentChanged
	}
	for _, step := range kind.remove {
		if at.do(ctx, step) != nil && !step.optional {
			return errAgentFailed
		}
	}
	if now, err := kind.look(ctx, at); err != nil || now.mark != "" {
		return errAgentFailed
	}
	return nil
}

func (p *Panel) CancelAgent() { p.agents.stop() }

func (p *Panel) ServiceShutdown() error {
	p.agents.stop()
	for end := time.Now().Add(outputWait); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if p.agents.working.TryLock() {
			break
		}
	}
	return nil
}

func agentEnvironment(own []string, program string, dirs []string) []string {
	path := ""
	kept := make([]string, 0, len(own)+1)
	for _, entry := range own {
		name, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, "PATH") {
			path = value
			continue
		}
		kept = append(kept, entry)
	}
	search := append([]string{filepath.Dir(program)}, dirs...)
	if path != "" {
		search = append(search, path)
	}
	return append(kept, "PATH="+strings.Join(search, string(os.PathListSeparator)))
}
