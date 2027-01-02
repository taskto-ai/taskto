package cliaccounts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/guidance"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/unattended"
	"taskto.ai/taskto/internal/usage"
)

type Turn interface {
	Spec() cliworker.TurnSpec
	Wait(ctx context.Context, after int) ([]cliworker.Event, bool, error)
	Over() bool
}

func (l localWorker) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	t, attached, err := l.Start(spec)
	if err != nil {
		return nil, false, err
	}
	return t, attached, nil
}

func (l localWorker) FindTurn(a cliowner.Account, id string) (Turn, error) {
	t, ok := l.TurnOf(a, id)
	if !ok {
		return nil, cliworker.ErrNotFound
	}
	return t, nil
}

func (l localWorker) StopTurn(a cliowner.Account, id string) error {
	l.StopTurnOf(a, id)
	return nil
}

func (l localWorker) Mark(context.Context) (cliworker.Mark, error) { return l.Worker.Mark(), nil }

func (l localWorker) BeginTurn(ctx context.Context, a cliowner.Account, id string, launch int, m cliworker.Mark) error {
	return l.BeginTurnOf(ctx, a, id, launch, m)
}

func (l localWorker) AllowQuestion(_ context.Context, a cliowner.Account, id, question string, m cliworker.Mark) error {
	return l.AllowQuestionOf(a, id, question, m)
}

func (l localWorker) EndTurn(ctx context.Context, a cliowner.Account, id string) (cliworker.TurnEnd, error) {
	return l.EndTurnOf(ctx, a, id)
}

func (l localWorker) KnownTurns(context.Context) ([]cliworker.KnownTurn, error) {
	return l.Worker.KnownTurns(), nil
}

type Authorizer func(*http.Request) (conversations.Principal, error)

func (s *Service) TurnRoutes(authorize Authorizer) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /cli/turn", s.authorized(authorize, s.holding(s.handleTurn)))
	mux.Handle("POST /cli/stop", s.authorized(authorize, s.handleStop))
	mux.Handle("POST /cli/wait", s.authorized(authorize, s.handleWait))
	return mux
}

const holdWait = 20 * time.Second

func (s *Service) SetGate(g *conversations.Gate) { s.gate = g }

func (s *Service) holding(h principalHandler) principalHandler {
	return func(w http.ResponseWriter, r *http.Request, p conversations.Principal) {
		holdCtx, stop := context.WithTimeout(r.Context(), holdWait)
		release, err := s.gate.Use(holdCtx, p.Conversation)
		stop()
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeConversationBusy, "the conversation is changing who can use it: try again shortly")
			return
		}
		defer release()
		if !s.stillActive(r.Context(), p) {
			apierr.Write(w, http.StatusForbidden, apierr.CodeConversationSharedTools, conversations.ErrShared.Error())
			return
		}
		h(w, r, p)
	}
}

type principalHandler func(w http.ResponseWriter, r *http.Request, p conversations.Principal)

func (s *Service) authorized(authorize Authorizer, h principalHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := authorize(r)
		var refusal *agenttools.Refusal
		switch {
		case errors.As(err, &refusal):
			code := refusal.Code
			if code == "" {
				code = refusalCode(refusal.Status)
			}
			apierr.Write(w, refusal.Status, code, refusal.Message)
			return
		case err != nil:
			serverError(w, r, err)
			return
		}
		h(w, r, p)
	})
}

func refusalCode(status int) apierr.Code {
	switch status {
	case http.StatusUnauthorized:
		return apierr.CodeNotLoggedIn
	case http.StatusNotFound:
		return apierr.CodeNotFound
	}
	return apierr.CodeBadRequest
}

var Models = map[cliworker.CLI][]string{
	cliworker.Claude: {"default", "opus", "sonnet", "haiku"},
	cliworker.Codex:  {"default"},
	cliworker.Grok:   {"default"},

	cliworker.OpenCode: {"default"},

	cliworker.Antigravity: append([]string{"default"}, cliworker.AntigravityModelSlugs()...),
}

var errNeedsConsent = errors.New("this CLI can't ask before it acts: allow everything for this conversation, then send the message again")

var errToolDenied = errors.New("this workspace's agent policy doesn't allow external tools, which a coding agent is")

var errAntigravityDenied = errors.New("this CLI can't ask before it acts, and this workspace's agent policy doesn't let anyone allow everything")

var turnIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

type turnRequest struct {
	ResumeAttempt string         `json:"resume_attempt,omitempty"`
	Turn          string         `json:"turn"`
	CLI           cliworker.CLI  `json:"cli"`
	Model         string         `json:"model"`
	Prompt        string         `json:"prompt"`
	History       []historyEntry `json:"history"`
	Replay        bool           `json:"replay"`
	Pinned        bool           `json:"pinned"`

	Account       string `json:"account,omitempty"`
	ModelRevision *int64 `json:"model_revision"`

	Inputs     []int64 `json:"inputs"`
	Unattended bool    `json:"unattended,omitempty"`

	work *unattended.Work
}

type historyEntry struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

const maxTurnBody = 512 << 10

const maxHandOff = 32 << 10

func (s *Service) handleTurn(w http.ResponseWriter, r *http.Request, p conversations.Principal) {
	var req turnRequest
	if !apierr.ReadJSON(w, r, &req, maxTurnBody) {
		return
	}
	if !turnIDPattern.MatchString(req.Turn) || !req.CLI.Runs() || req.Prompt == "" || req.ModelRevision == nil || !knownModel(req.CLI, req.Model) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "turn, cli, model, prompt and model_revision are required, and the model must be one the CLI offers")
		return
	}
	out := newEventWriter(w)
	fail := func(status cliworker.Status, msg string) {
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: status, Text: msg})
	}
	if s.policy == nil {
		serverError(w, r, agentpolicy.ErrNoPolicy)
		return
	}
	if fromAssistant(p) {
		if err := s.assistantMay(p, req.CLI); err != nil {
			fail(cliworker.StatusFailed, err.Error())
			return
		}
	}
	id := fmt.Sprintf("c%d-%s", p.Conversation, req.Turn)
	if req.Unattended && req.ResumeAttempt != "" && len(req.Inputs) == 1 && s.waits != nil {
		if err := s.waits.RecordGoneOn(r.Context(), p.Conversation, req.ResumeAttempt, req.Inputs[0]); err != nil {
			(&unattendedTurn{s: s, out: out, p: p, id: id}).lost(r.Context(), "that it goes on after a limit could not be recorded", err)
			return
		}
	}
	work, err := s.workOf(r.Context(), p.Conversation, id, req.Inputs)
	if err != nil {
		(&unattendedTurn{s: s, out: out, p: p, id: id}).lost(r.Context(), "whether it is unattended could not be read", err)
		return
	}
	if work != nil {
		req.work = work
		s.handleUnattended(r.Context(), out, p, req, id)
		return
	}
	if req.Unattended {
		slog.WarnContext(r.Context(), "cli turn: refused, no work was found for an unattended submission", "conversation", p.Conversation, "turn", id)
		fail(cliworker.StatusFailed, unattendedNoWork)
		return
	}
	defer s.runsAsOrdinary(id)()
	external, err := s.policy.Admit(r.Context(), agentpolicy.Request{Workspace: p.Workspace, Kind: agentpolicy.KindToolCall, Class: string(agenttools.ClassExternal)})
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !external.Allowed {
		agentpolicy.Refused(r.Context(), s.policy, p.Workspace, p.User, external.Reason)
		out.write(cliworker.Event{Type: cliworker.EventNotice, Code: cliworker.NoticeAgentToolDenied, Text: errToolDenied.Error()})
		fail(cliworker.StatusFailed, errToolDenied.Error())
		return
	}
	if s.containerOnly(req.CLI) {
		fail(cliworker.StatusFailed, req.CLI.Name()+" runs only where every person is a Unix user of their own: the operator's CLI worker container")
		return
	}
	onComputer := func() bool { return s.runsOnComputer(r.Context(), p, req, id) }
	serverOK := true
	if err := s.Usable(r.Context()); err != nil {
		if !errors.Is(err, ErrNoBoundary) || !onComputer() {
			if errors.Is(err, ErrOff) || errors.Is(err, ErrNoBoundary) {
				fail(cliworker.StatusFailed, err.Error())
				return
			}
			serverError(w, r, err)
			return
		}
		serverOK = false
	}
	if ok, err := s.cliAvailable(r.Context(), req.CLI); serverOK && (err != nil || !ok) {
		if !onComputer() {
			if err != nil {
				workerError(w, r, ref{cli: req.CLI}, err)
				return
			}
			fail(cliworker.StatusFailed, req.CLI.Name()+" is not installed on this server")
			return
		}
		serverOK = false
	}

	admitted, err := s.lockTurn(r.Context(), id)
	if err != nil {
		return
	}
	defer admitted()
	t, found, err := s.placed().FindTurn(r.Context(), p.User, id, serverOK)
	if err != nil {
		workerError(w, r, ref{cli: req.CLI}, err)
		return
	}
	if found {
		var ok bool
		if sp := t.Spec(); sp.User != p.User || sp.Conversation != p.Conversation || sp.CLI != req.CLI {
			fail(cliworker.StatusFailed, "this turn belongs to another conversation")
			return
		}
		if t, ok = s.mendLost(r.Context(), out, p, req, t); !ok {
			return
		}
		rev, owned := s.revisionAfter(r.Context(), p, id, *req.ModelRevision)
		admitted()
		s.chain(r.Context(), out, p, req, id, t, rev, true, owned)
		return
	}

	if req.Replay && req.CLI == cliworker.OpenCode {
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, EffectsUnknown: true, Text: "OpenCode's previous turn was interrupted by a restart, and a prompt it may have received is never sent again on its own: check what it did, then send your message again"})
		return
	}

	d, err := s.turnDecision(r.Context(), p, req)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if err := assistantChoice(p, d.c); err != nil {
		fail(cliworker.StatusFailed, err.Error())
		return
	}
	if d.refusal == "" && !d.login {
		if err := s.admitChoice(r.Context(), p.User, p.Workspace, d.c, req.CLI, req.Model); err != nil {
			if denied, ok := agentpolicy.AsDenied(err); ok {
				apierr.WriteError(w, denied.API())
				return
			}
			serverError(w, r, err)
			return
		}
	}
	switch {
	case d.refusal != "":
		fail(cliworker.StatusFailed, d.refusal)
		return
	case d.login:
		out.write(cliworker.Event{Type: cliworker.EventLoginRequired, Text: req.CLI.Name() + " needs you to sign in again"})
		fail(cliworker.StatusLoginRequired, req.CLI.Name()+" needs you to sign in again")
		return
	case req.Pinned && !d.allows(req.CLI, req.Model):
		fail(cliworker.StatusFailed, "the model this reply was continued on can't run now: choose another model and try again")
		return
	}
	c, notice := d.c, d.notice
	rev := *req.ModelRevision
	if notice != "" {
		if err := s.modelUnchanged(r.Context(), p, rev); err != nil {
			fail(cliworker.StatusFailed, modelRefusal(err))
			return
		}
	}
	if limited, _ := c.waitReset(req.CLI, req.Model, time.Now()); limited && !fromAssistant(p) && c.cli() == req.CLI && c.waitKey() != "" && s.waitsEnabled(r.Context(), p.User) {
		if !req.Pinned && req.Account == "" && !req.Replay {
			if hop := s.hopOnce(r.Context(), p, id, c.title()+" reached its usage limit", "The CLI reached its usage limit before starting. Continue the request.", rev); hop != nil {
				s.finish(out, passed{done: cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed}, hop: hop, last: 1}, cliworker.Tokens{}, nil, 0)
				return
			}
		}
		s.waitAfterLimit(r.Context(), p, req, c, rev)
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, Limited: true, Text: "the account has reached its usage limit"})
		return
	}
	reserved, err := s.reserveTurn(r.Context(), p, id, c, req.CLI, req.Model)
	if err != nil {
		if exceeded, ok := budgets.AsExceeded(err); ok {
			apierr.WriteError(w, exceeded.API())
			return
		}
		if full, ok := instancelimits.AsFull(err); ok {
			apierr.WriteError(w, full.API())
			return
		}
		serverError(w, r, err)
		return
	}
	hold := s.holdTurn(r.Context(), id, p, reserved)
	note := ""
	if req.Replay {
		note = "Your previous turn was interrupted by a restart, so some of its steps may already have run: " +
			"check before you repeat anything. Continue the task:\n\n"
	}
	if err = s.waitForComputer(r.Context(), out, p, req, id, c); err == nil {
		t, err = s.startFirst(r.Context(), p, req, id, c, note)
	}
	if err != nil {
		s.settleHold(r.Context(), hold, err)
	}
	if errors.Is(err, errAssistantBusy) {
		fail(cliworker.StatusFailed, err.Error())
		return
	}
	if errors.Is(err, errTurnStopped) {
		fail(cliworker.StatusStopped, "")
		return
	}
	if errors.Is(err, errNeedsConsent) {
		fail(cliworker.StatusFailed, err.Error())
		return
	}
	if errors.Is(err, errAntigravityDenied) {
		out.write(cliworker.Event{Type: cliworker.EventNotice, Code: cliworker.NoticeAgentAntigravityDenied, Text: err.Error()})
		fail(cliworker.StatusFailed, err.Error())
		return
	}
	if errors.Is(err, ErrNodeOffline) || errors.Is(err, errNodeGone) || errors.Is(err, errNodeRefused) || errors.Is(err, cliworker.ErrHeld) || errors.Is(err, cliworker.ErrUnsafeAccount) || errors.Is(err, cliworker.ErrAsksAlways) {
		fail(cliworker.StatusFailed, err.Error())
		if errors.Is(err, ErrNodeOffline) {
			s.nodeOffline(r.Context(), p)
		}
		return
	}
	if err != nil && !out.started && outage(err) {
		workerError(w, r, ref{cli: req.CLI}, err)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "cli turn: the worker refused it", "conversation", p.Conversation, "cli", c.cli(), "err", err)
		fail(cliworker.StatusFailed, "the CLI worker refused the turn: "+err.Error())
		return
	}
	if req.Replay {
		out.write(cliworker.Event{Type: cliworker.EventInterrupted, Text: "the previous run of this turn was interrupted by a restart; resuming"})
	}
	if notice != "" {
		next, wrote, err := s.switchModel(r.Context(), p, req.CLI, c.cli(), rev)
		if err != nil {
			_ = s.placed().StopTurn(r.Context(), p.User, id)
			s.watchHold(hold)
			s.returnFiles(p.Conversation, id)
			fail(cliworker.StatusFailed, modelRefusal(err))
			return
		}
		rev = next
		if wrote {
			s.recordModelWrite(r.Context(), p, id, rev)
		}
		out.write(cliworker.Event{Type: cliworker.EventNotice, Text: notice})
	}
	admitted()
	s.chain(r.Context(), out, p, req, id, t, rev, false, true)
}

func (s *Service) mendLost(ctx context.Context, out *eventWriter, p conversations.Principal, req turnRequest, t Turn) (Turn, bool) {
	lost, ok := lostRow(t)
	if !ok {
		return t, true
	}
	next, err := s.replaceLost(ctx, p, req, lost)
	if startUnknown(err) && !s.holdsTurn(lost.turnID) {
		s.watchRunning(context.WithoutCancel(ctx), p, lost.turnID)
	}
	switch {
	case err == nil:
		out.write(cliworker.Event{Type: cliworker.EventInterrupted, Text: "the previous run of this turn was interrupted by a restart; resuming"})
		return next, true
	case errors.Is(err, errTurnStopped):
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusStopped})
	case errors.Is(err, errNoReplacement):
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, EffectsUnknown: true, Text: lostText})
	case errors.Is(err, ErrNodeOffline), errors.Is(err, errNodeGone), errors.Is(err, errNodeRefused), errors.Is(err, cliworker.ErrHeld), errors.Is(err, cliworker.ErrUnsafeAccount), errors.Is(err, cliworker.ErrAsksAlways):
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, Text: err.Error()})
	default:
		slog.ErrorContext(ctx, "cli turn: a lost turn could not be replaced", "turn", lost.turnID, "err", err)
		out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, Text: "the turn could not be resumed on your computer"})
	}
	return nil, false
}

func (s *Service) startOnServer(ctx context.Context, p conversations.Principal, id string, spec cliworker.TurnSpec, resumed bool, work *unattended.Work) (Turn, bool, error) {
	if err := s.Usable(ctx); err != nil {
		return nil, false, err
	}
	if _, found, err := s.nodeRowOf(ctx, p.User, id); err != nil || found {
		return nil, false, errors.New("this turn is already running on a computer")
	}
	if s.beforeServerStart != nil {
		s.beforeServerStart()
	}
	if resumed && !s.ownerHolds(ctx, p) {
		return nil, false, errTurnStopped
	}
	effort, err := s.conversationEffort(ctx, p.Conversation, spec.CLI)
	if err != nil {
		return nil, false, err
	}
	spec.Effort = effort
	if work != nil {
		return s.sendUnattended(spec)
	}
	return s.worker.StartTurn(spec)
}

func (s *Service) start(ctx context.Context, p conversations.Principal, req turnRequest, id string, c choice, note string) (Turn, error) {
	if c.free && c.row.id == 0 {
		r, err := s.createFreeOpenCode(ctx, p.User)
		if err != nil {
			return nil, err
		}
		c.row = r
	}
	if c.shared != nil && c.row.id == 0 {
		r, err := s.createUsageRow(ctx, p.User, *c.shared)
		if err != nil {
			return nil, err
		}
		c.row = r
	}
	acct, cli := c.row, c.cli()
	assistant := fromAssistant(p)
	noFiles := assistant || req.work != nil && !req.work.Files
	noTools := assistant || req.work != nil && !req.work.Tools
	if noFiles {
		note += filesNote(clifiles.Prepared{})
	} else {
		note += s.prepareFiles(ctx, p, id, cli, acct.node)
	}
	started := false
	defer func() {
		if !started {
			s.forgetFiles(p.Conversation, id)
		}
	}()
	perms, err := s.conversationPermissions(ctx, p.Conversation)
	if err != nil {
		return nil, err
	}
	if assistant || req.work != nil {
		perms = cliworker.Ask
	}
	effort, err := s.conversationEffort(ctx, p.Conversation, cli)
	if err != nil {
		return nil, err
	}
	spec := cliworker.TurnSpec{NoFiles: req.work != nil && noFiles, ID: id, User: p.User, CLI: cli, Slot: acct.ref.slot, Conversation: p.Conversation, Prompt: req.Prompt, Permissions: perms, Effort: effort, Unattended: req.work != nil && s.waitsForAnswers(*req.work)}
	spec.Model = c.modelFor(req.CLI, req.Model)
	if cli.NeedsContainer() && perms != cliworker.AllowAll {
		if s.allowAllCapped(ctx, p.Workspace) {
			agentpolicy.Refused(ctx, s.policy, p.Workspace, p.User, agentpolicy.ReasonAllowAll)
			return nil, errAntigravityDenied
		}
		return nil, errNeedsConsent
	}
	if acct.node == 0 && !cli.NeedsContainer() && !noTools {
		if spec.Tools, err = s.toolsFor(ctx, id, p); err != nil {
			return nil, err
		}
	}
	if noTools && s.tools.Load() != nil && s.ToolsReachable() {
		spec.KeepToolsURL = s.toolsURL()
	}
	if c.shared != nil {
		a, err := s.Account(ctx, p.User)
		if err != nil {
			return nil, err
		}
		token, err := s.mintToken(proxyClaims{Account: c.shared.ID, Revision: c.shared.waitLogin, User: p.User, Identity: a.Identity, Workspace: p.Workspace, Conversation: p.Conversation, Turn: id, Assistant: assistant})
		if err != nil {
			return nil, err
		}
		spec.Proxy = &cliworker.Proxy{URL: s.shared.ProxyURL, Token: token, Model: c.shared.Model}
	}
	at := acct.pin()
	session, found, err := s.session(ctx, p.Conversation, at)
	if err != nil {
		return nil, err
	}
	told := ""
	if found {
		told, err = s.skillsTold(ctx, p.Conversation, at, session)
		if errors.Is(err, sql.ErrNoRows) {
			found = false
		} else if err != nil {
			return nil, err
		}
	}
	if found {
		last, err := s.lastSession(ctx, p.Conversation)
		if err != nil {
			return nil, err
		}
		found = last == at
	}
	var sections guidance.Sections
	private := false
	if !noTools {
		if sections, private, err = s.carrySkills(ctx, p, spec.Tools != nil); err != nil {
			return nil, err
		}
	}
	switch {
	case found && private == (told != sharedSession):
		spec.Session, spec.Resume = session, true
	case cli != cliworker.Codex && cli != cliworker.OpenCode && cli != cliworker.Antigravity:
		spec.Session = newUUID()
	}
	if req.work != nil && req.work.Continues && !spec.Resume {
		return nil, errSessionLost
	}
	if spec.Session != "" {
		if err := whileBusy(ctx, func() error { return s.useSession(ctx, p.Conversation, at, spec.Session) }); err != nil {
			return nil, err
		}
	}
	if len(req.History) > 0 {
		if spec.Resume {
			spec.FreshPrompt = handOff(req.History, req.Prompt)
		} else {
			spec.Prompt = handOff(req.History, req.Prompt)
		}
	}
	hash := tellSkills(&spec, sections, private, told, note)
	s.expectSkills(id, hash)
	if c.shared == nil {
		unlock := s.lockAccount(watchKey{p.User, acct.ref})
		defer unlock()
		var now row
		var ok bool
		if req.Account != "" {
			now, ok, err = s.loadSelected(ctx, p, acct.ref)
		} else {
			now, ok, err = s.load(ctx, p.User, acct.ref)
		}
		if err != nil {
			s.endTurn(id)
			return nil, err
		}
		if !ok || now.pin() != at || ((req.Account != "" || req.ResumeAttempt != "") && now.state != Connected) {
			s.endTurn(id)
			return nil, errors.New("the account was moved or disconnected")
		}
		if cli == cliworker.OpenCode && (now.state != Connected || now.createdAt != acct.createdAt) {
			s.endTurn(id)
			return nil, errors.New("the OpenCode account was disconnected")
		}
	}
	if req.ResumeAttempt != "" {
		checked, err := s.resumeDecision(ctx, p, req)
		if err != nil || checked.refusal != "" || checked.c.waitKey() != c.waitKey() {
			return nil, errors.New("the scheduled account changed")
		}
		if limited, _ := checked.c.waitReset(req.CLI, req.Model, time.Now()); limited {
			return nil, errors.New("the scheduled account reached its usage limit")
		}
	}
	claim := s.claimPin(id, at)
	if claim.live && claim.prior != at {
		return nil, errors.New("this turn is already running on another account")
	}
	if !claim.live {
		s.noteFunding(id, fundingOfChoice(c))
	}
	var t Turn
	var attached bool
	if acct.node != 0 {
		t, attached, err = s.startOnNode(ctx, p, c, id, spec, req.ResumeAttempt != "")
	} else {
		t, attached, err = s.startOnServer(ctx, p, id, spec, req.ResumeAttempt != "", req.work)
	}
	s.finishStart(id, claim, attached, err)
	if err != nil {
		s.endTurn(id)
		return nil, err
	}
	if !attached && c.shared == nil {
		s.trackLimits(id, watchKey{p.User, acct.ref}, at)
	}
	started = true
	slog.InfoContext(ctx, "cli turn started", "turn", id, "conversation", p.Conversation, "user", p.User, "account", c.key(), "resume", spec.Resume)
	return t, nil
}

const maxPromptBytes = 90 << 10

func (s *Service) markStopped(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, at := range s.stops {
		if now.Sub(at) > time.Hour {
			delete(s.stops, k)
		}
	}
	s.stops[id] = now
}

func (s *Service) isStopped(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.stops[id]
	return ok
}

func (s *Service) beginSending(execution string) func() {
	s.mu.Lock()
	if s.sending == nil {
		s.sending = map[string]int{}
	}
	s.sending[execution]++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.sending[execution]--; s.sending[execution] <= 0 {
			delete(s.sending, execution)
		}
	}
}

func (s *Service) isSending(execution string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sending[execution] > 0
}

func chainID(id string, n int) string {
	if n == 0 {
		return id
	}
	return id + "-s" + strconv.Itoa(n)
}

func (s *Service) SetPermissionWatch(watch func(int64, int64) func()) { s.watchPermissions = watch }

func (s *Service) watchTurn(p conversations.Principal) func() {
	if s.watchPermissions == nil {
		return func() {}
	}
	return s.watchPermissions(p.User, p.Conversation)
}

func (s *Service) chain(ctx context.Context, out *eventWriter, p conversations.Principal, req turnRequest, id string, t Turn, rev int64, reattach, ownsModel bool) {
	defer s.watchTurn(p)()
	tried := map[string]bool{}
	offset := 0
	var total cliworker.Tokens
	var last *cliworker.Tokens
	engine := t.Spec().CLI
	settling := context.WithoutCancel(ctx)
	var unrecorded []*budgets.Reservation
	defer func() {
		for _, reserved := range unrecorded {
			reserved.Release(settling)
		}
	}()
	for n := 0; ; n++ {
		segment := t.Spec().ID
		hold, err := s.joinHold(ctx, p, segment, t.Over())
		if err != nil {
			s.watchHoldOf(segment)
			return
		}
		before, known := s.choiceOf(ctx, p, t.Spec())
		if known {
			tried[before.key()] = true
		}
		s.emitFiles(ctx, out, p.Conversation, t.Spec().ID)
		res, ok := s.pass(ctx, out, p, t, req, offset, hold)
		if !ok {
			return
		}
		s.leaveHold(hold)
		switch {
		case !s.confirmedOver(settling, t):
			s.watchHold(hold)
		case res.hasUsage:
			s.endHold(settling, hold)
		default:
			unrecorded = append(unrecorded, s.endSlot(hold))
		}
		if req.work != nil {
			s.settleNow(segment)
			if s.shownAsLost(ctx, out, p, segment) {
				return
			}
		}
		total = total.Plus(res.tokens)
		if t.Spec().CLI != engine {
			last = nil
		} else if res.call != nil {
			last = res.call
		}
		nextID := chainID(id, n+1)
		next, found, nextErr := s.placed().FindTurn(ctx, p.User, nextID, s.Usable(ctx) == nil)
		if errors.Is(nextErr, ErrNodeOffline) || errors.Is(nextErr, errNodeRow) {
			text := ErrNodeOffline.Error()
			if errors.Is(nextErr, errNodeRow) {
				text = errNodeRow.Error()
			}
			out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, Text: text, Tokens: spent(total)})
			return
		}
		notice := s.switchNotice(nextID)
		if found {
			recorded, written := s.revisionAfter(ctx, p, nextID, rev)
			if !written && t.Spec().CLI != next.Spec().CLI {
				if err := s.modelUnchanged(ctx, p, rev); err != nil {
					_ = s.placed().StopTurn(ctx, p.User, nextID)
					out.write(cliworker.Event{Type: cliworker.EventDone, Status: cliworker.StatusFailed, Text: modelRefusal(err), Tokens: spent(total)})
					return
				}
			}
			var ok bool
			if next, ok = s.mendLost(ctx, out, p, req, next); !ok {
				return
			}
			rev = recorded
			ownsModel = ownsModel || written
			if !next.Over() && !s.holdsTurn(nextID) && !s.reserveFound(ctx, p, req, nextID, next, &res) {
				next = nil
			}
		}
		if !found && req.work == nil && !req.Pinned && req.Account == "" && !syntheticEnd(t) {
			next, notice = s.switchAfter(ctx, out, p, req, t, &res, id, nextID, tried, &rev, n < maxSwitches, !reattach, ownsModel)
			if res.hop != nil && s.isStopped(id) {
				res.hop = nil
			}
		}
		if next == nil {
			res.done.Limited = res.done.Status == cliworker.StatusFailed && res.hop == nil && res.limited && (req.work == nil || res.done.EndedAtLimit()) && s.modelUnchanged(ctx, p, rev) == nil
			if res.done.Limited && !fromAssistant(p) && req.work == nil && s.waits != nil && !s.isStopped(id) {
				if c, ok := s.choiceOf(ctx, p, t.Spec()); ok && known && c.waitKey() == before.waitKey() && c.row.pin() == s.turnPin(ctx, p.User, t.Spec()) {
					s.waitAfterLimit(ctx, p, req, c, rev)
				}
			}
			if res.refused {
				out.write(budgetNotice())
			}
			s.finish(out, res, total, last, offset)
			return
		}
		offset += res.last + 1
		out.write(cliworker.Event{Seq: offset, Type: cliworker.EventNotice, Text: notice})
		t = next
	}
}

type passed struct {
	done        cliworker.Event
	last        int
	trail       cliworker.LimitTrail
	refusedLast bool
	limited     bool
	model       string
	reported    string
	text        string
	tokens      cliworker.Tokens
	call        *cliworker.Tokens
	hasUsage    bool
	hop         *modelHop
	refused     bool
}

func (r *passed) endedAtLimit(cli cliworker.CLI, standing bool) bool {
	return r.done.Status == cliworker.StatusFailed && (r.refusedLast || r.trail.EndedBy(r.done, cli, standing))
}

func spent(total cliworker.Tokens) *cliworker.Tokens {
	if total.Empty() {
		return nil
	}
	return &total
}

func (s *Service) finish(out *eventWriter, res passed, total cliworker.Tokens, last *cliworker.Tokens, offset int) {
	res.done.Tokens = spent(total)
	res.done.Last = last
	if res.done.Status == cliworker.StatusStopped && res.done.Text == cliworker.StoppedOnComputer {
		res.done.Code = cliworker.StoppedOnComputerCode
	}
	if res.hop == nil {
		res.done.Seq += offset
		out.write(res.done)
		return
	}
	res.done.Seq = offset + res.last + 1
	res.done.Continue, res.done.Note = true, res.hop.note
	out.write(cliworker.Event{Seq: offset + res.last, Type: cliworker.EventNotice, Text: res.hop.notice})
	out.write(res.done)
}

func (s *Service) pass(ctx context.Context, out *eventWriter, p conversations.Principal, t Turn, req turnRequest, offset int, hold *turnHold) (passed, bool) {
	record := context.WithoutCancel(ctx)
	spec := t.Spec()
	at := s.turnPin(record, p.User, spec)
	res := passed{model: spec.Model}
	for seen, hidden := 0, 0; ; {
		events, done, err := t.Wait(ctx, seen)
		if req.work != nil && s.shownAsLost(ctx, out, p, spec.ID) {
			err = errors.Join(err, errDeclaredGone)
		}
		if err != nil {
			release := s.watchTurn(p)
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer release()
				over := s.drain(record, p, t, seen, at, res)
				s.leaveHold(hold)
				if over && s.confirmedOver(record, t) {
					s.endHold(record, hold)
					if req.work != nil {
						s.settleNow(spec.ID)
					}
					return
				}
				s.watchHold(hold)
			}()
			return res, false
		}
		asks := false
		for _, e := range events {
			seen = e.Seq
			e.Seq -= hidden
			e = s.seen(spec, e)
			s.recordEvent(record, p, at, spec.ID, e)
			res.trail.Follow(e, spec.CLI, res.model)
			switch e.Type {
			case cliworker.EventUsage:
				res.count(e)
				if e.Last != nil {
					res.call = e.Last
				}
			case cliworker.EventReady:
				hidden++
				continue
			case cliworker.EventText:
				if len(res.text) < 8<<10 {
					res.text += e.Text
				}
			case cliworker.EventDone:
				res.done, res.last = e, e.Seq
				if spec.Proxy != nil {
					s.mu.Lock()
					_, res.refusedLast = s.proxyLimited[spec.ID]
					delete(s.proxyLimited, spec.ID)
					s.mu.Unlock()
				}
				res.limited = res.endedAtLimit(spec.CLI, false)
				if res.trail.Reported() && e.Status == cliworker.StatusFailed && !res.limited {
					slog.InfoContext(record, "cli turn: a usage limit was reported on the way, and the turn went on and failed for another reason", "turn", spec.ID, "cli", spec.CLI)
				}
				s.recordTokens(record, p, t, res)
				if sum := s.finishFiles(record, p, spec); !sum.Empty() {
					out.write(cliworker.Event{Type: cliworker.EventFiles, Files: &sum})
				}
				continue
			}
			e.Seq += offset
			out.write(e)
			asks = asks || e.Type == cliworker.EventPermission
		}
		if asks && !done && req.work != nil {
			if err := s.followWait(record, *req.work); err != nil {
				slog.WarnContext(record, "cli turn: whether a turn waits for its owner could not be read; it is read again", "turn", spec.ID, "err", err)
			}
		}
		if done {
			return res, true
		}
	}
}

func (s *Service) recordTokens(ctx context.Context, p conversations.Principal, t Turn, res passed) {
	if !res.hasUsage {
		return
	}
	spec := t.Spec()
	entry := usage.Entry{
		User: p.User, Workspace: p.Workspace, Source: usage.SourceCLI, Engine: string(spec.CLI), Model: res.recordedModel(), Funding: s.fundingOf(ctx, p, t),
		Input: res.tokens.Input, Output: res.tokens.Output, CacheRead: res.tokens.CacheRead, CacheWrite: res.tokens.CacheWrite,
		Turns: 1, At: time.Now(), Turn: spec.ID,
	}
	if err := usage.Record(ctx, s.db, entry); err != nil {
		slog.ErrorContext(ctx, "cli turn: recording token usage", "conversation", p.Conversation, "err", err)
	}
}

func (r passed) recordedModel() string {
	if r.reported != "" && usage.ValidModel(r.reported) {
		return r.reported
	}
	return usableModel(r.model)
}

func usableModel(model string) string {
	if !usage.ValidModel(model) {
		return ""
	}
	return model
}

func fundingOfChoice(c choice) usage.Funding {
	switch {
	case c.row.node != 0:
		return usage.FundingPairedComputer
	case c.shared != nil:
		return usage.FundingWorkspaceCLIAccount
	case c.onFreeModels():
		return ""
	}
	return usage.FundingPersonalCLILogin
}

func (s *Service) noteFunding(id string, f usage.Funding) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fundings[id] = f
}

func (s *Service) fundingOf(ctx context.Context, p conversations.Principal, t Turn) usage.Funding {
	spec := t.Spec()
	s.mu.Lock()
	f, noted := s.fundings[spec.ID]
	s.mu.Unlock()
	switch {
	case noted:
		return f
	case isNodeTurn(t):
		return usage.FundingPairedComputer
	case sharedOfSlot(spec.Slot) != 0:
		return usage.FundingWorkspaceCLIAccount
	}
	acct, found, err := s.accountOf(ctx, p.User, spec)
	if err != nil || !found {
		return ""
	}
	return fundingOfChoice(choice{row: acct})
}

func isNodeTurn(t Turn) bool {
	_, ok := t.(*nodeTurn)
	return ok
}

func (s *Service) choiceOf(ctx context.Context, p conversations.Principal, spec cliworker.TurnSpec) (choice, bool) {
	if id := sharedOfSlot(spec.Slot); id != 0 {
		a, ok, err := s.sharedAccount(ctx, p.Workspace, id)
		if err != nil || !ok {
			return choice{}, false
		}
		r, ok, err := s.accountOf(ctx, p.User, spec)
		if err != nil || !ok {
			return choice{}, false
		}
		return choice{row: r, shared: &a}, true
	}
	r, ok, err := s.load(ctx, p.User, ref{spec.CLI, spec.Slot})
	if err != nil || !ok {
		return choice{}, false
	}
	return choice{row: r}, true
}

func (s *Service) stopped(ctx context.Context, p conversations.Principal, t Turn, res passed) string {
	switch res.done.Status {
	case cliworker.StatusLoginRequired:
		return "needs you to sign in again"
	case cliworker.StatusFailed:
	default:
		return ""
	}
	c, ok := s.choiceOf(ctx, p, t.Spec())
	if !ok {
		return ""
	}
	limited, until := c.limited(res.model, time.Now())
	if res.endedAtLimit(t.Spec().CLI, limited) {
		return "reached its usage limit" + untilText(until)
	}
	return ""
}

func (s *Service) switchAfter(ctx context.Context, out *eventWriter, p conversations.Principal, req turnRequest, t Turn, res *passed, id, nextID string, tried map[string]bool, rev *int64, canSwitch, mayHop, ownsModel bool) (Turn, string) {
	why := s.stopped(ctx, p, t, *res)
	if why == "" || fromAssistant(p) || s.isStopped(id) || !s.stillActive(ctx, p) {
		return nil, ""
	}
	if t.Spec().CLI == cliworker.OpenCode {
		return nil, ""
	}
	if on, err := s.switchingOn(ctx, p.User); err != nil || !on {
		return nil, ""
	}
	from := t.Spec().CLI.Name()
	if c, ok := s.choiceOf(ctx, p, t.Spec()); ok {
		from = c.title()
	}
	note := "The previous agent (" + from + ") stopped part-way through this request: it " + why + ". " +
		"Some of its steps may already have run, and it may have changed files in the working directory: " +
		"check before you redo anything, then carry on with the request."
	if strings.TrimSpace(res.text) != "" {
		note += "\n\nWhat it had said so far, where \\@ stands for a plain at sign:\n\n" + quoteAtSigns(strings.TrimSpace(res.text))
	}
	var next choice
	ok := false
	if canSwitch {
		var err error
		if next, ok, err = s.nextChoice(ctx, p, req, tried); err != nil {
			slog.ErrorContext(ctx, "cli turn: choosing the next account", "conversation", p.Conversation, "err", err)
			return nil, ""
		}
	}
	if !ok {
		if !mayHop {
			return nil, ""
		}
		res.hop = s.hopOnce(ctx, p, t.Spec().ID, from+" "+why, note, *rev)
		return nil, ""
	}
	note += "\n\n"
	if err := s.modelUnchanged(ctx, p, *rev); err != nil {
		slog.WarnContext(ctx, "cli turn: not switching, the model was not left as this turn found it", "conversation", p.Conversation, "err", err)
		return nil, ""
	}
	admitted, err := s.lockTurn(ctx, nextID)
	if err != nil {
		return nil, ""
	}
	defer admitted()
	if t, found, err := s.placed().FindTurn(ctx, p.User, nextID, s.Usable(ctx) == nil); err != nil || found {
		return t, s.switchNotice(nextID)
	}
	reserved, err := s.reserveContinuation(ctx, p, nextID, next, req.CLI, req.Model)
	if err != nil {
		if _, exceeded := budgets.AsExceeded(err); exceeded {
			slog.InfoContext(ctx, "cli turn: not switching, the monthly spending cap is reached", "conversation", p.Conversation)
			res.refused = true
		} else {
			slog.ErrorContext(ctx, "cli turn: reserving for the next account", "conversation", p.Conversation, "err", err)
		}
		return nil, ""
	}
	settling := context.WithoutCancel(ctx)
	hold := s.holdTurn(settling, nextID, p, reserved)
	tn, err := s.start(ctx, p, req, nextID, next, note)
	if err != nil {
		s.settleHold(settling, hold, err)
		slog.ErrorContext(ctx, "cli turn: switching", "conversation", p.Conversation, "err", err)
		return nil, ""
	}
	if mayHop || ownsModel {
		written, wrote, err := s.switchModel(ctx, p, t.Spec().CLI, next.cli(), *rev)
		if err != nil {
			_ = s.placed().StopTurn(ctx, p.User, nextID)
			s.watchHold(hold)
			s.returnFiles(p.Conversation, nextID)
			slog.WarnContext(ctx, "cli turn: not switching, the model changed while the next account started", "conversation", p.Conversation, "err", err)
			return nil, ""
		}
		*rev = written
		if wrote {
			s.recordModelWrite(ctx, p, nextID, written)
		}
	}
	if s.isStopped(id) {
		_ = s.placed().StopTurn(ctx, p.User, nextID)
	}
	notice := fmt.Sprintf("%s %s: continuing on %s", from, why, next.title())
	s.mu.Lock()
	s.switches[nextID] = notice
	s.mu.Unlock()
	return tn, notice
}

func (s *Service) reserveFound(ctx context.Context, p conversations.Principal, req turnRequest, nextID string, next Turn, res *passed) bool {
	settling := context.WithoutCancel(ctx)
	admitted, err := s.lockTurn(settling, nextID)
	if err != nil {
		return false
	}
	defer admitted()
	if s.holdsTurn(nextID) {
		return true
	}
	c, ok := s.choiceOf(ctx, p, next.Spec())
	if !ok {
		_, _ = s.holdRunning(settling, p, nextID)
		return true
	}
	reserved, err := s.reserveContinuation(ctx, p, nextID, c, req.CLI, req.Model)
	if err == nil {
		s.holdTurn(settling, nextID, p, reserved)
		return true
	}
	if _, exceeded := budgets.AsExceeded(err); exceeded {
		slog.InfoContext(ctx, "cli turn: not continuing, the monthly spending cap is reached", "conversation", p.Conversation)
		res.refused = true
	} else {
		slog.ErrorContext(ctx, "cli turn: reserving for the account the turn moved to", "conversation", p.Conversation, "err", err)
	}
	_ = s.placed().StopTurn(ctx, p.User, nextID)
	s.watchRunning(settling, p, nextID)
	return false
}

func (s *Service) stillActive(ctx context.Context, p conversations.Principal) bool {
	now, err := s.principalNow(ctx, p.Conversation, fromAssistant(p))
	return err == nil && now == p
}

func (s *Service) ownerHolds(ctx context.Context, p conversations.Principal) bool {
	now, err := conversations.PrivatePrincipalOf(ctx, s.db, p.Conversation)
	return err == nil && now.User == p.User && now.Workspace == p.Workspace
}

func (s *Service) switchNotice(nextID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.switches[nextID]; ok {
		return n
	}
	return "continuing on another account"
}

func (s *Service) modelUnchanged(ctx context.Context, p conversations.Principal, rev int64) error {
	if s.models.Revision == nil {
		return nil
	}
	now, err := s.models.Revision(ctx, p.AgentConversation)
	if err != nil {
		return err
	}
	if now != rev {
		return ErrModelChanged
	}
	return nil
}

func (s *Service) switchModel(ctx context.Context, p conversations.Principal, from, to cliworker.CLI, rev int64) (int64, bool, error) {
	if from == to || s.models.Set == nil {
		return rev, false, nil
	}
	next, err := s.models.Set(context.WithoutCancel(ctx), p.AgentConversation, cliProviderPrefix+string(to), "default", rev)
	if errors.Is(err, ErrModelChanged) {
		return rev, false, err
	}
	if err != nil {
		slog.WarnContext(ctx, "cli turn: setting the conversation's model after a switch", "conversation", p.Conversation, "err", err)
		return rev, false, nil
	}
	return next, true, nil
}

func (s *Service) recordModelWrite(ctx context.Context, p conversations.Principal, turn string, rev int64) {
	_, err := s.db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO cli_model_writes (conversation_id, turn_id, revision) VALUES (?, ?, ?)
		ON CONFLICT (conversation_id, turn_id) DO UPDATE SET revision = excluded.revision`, p.Conversation, turn, rev)
	if err != nil {
		slog.WarnContext(ctx, "cli turn: recording the model revision a switch reached", "conversation", p.Conversation, "err", err)
	}
}

func (s *Service) revisionAfter(ctx context.Context, p conversations.Principal, turn string, rev int64) (int64, bool) {
	var recorded int64
	err := s.db.QueryRowContext(ctx, `SELECT revision FROM cli_model_writes WHERE conversation_id = ? AND turn_id = ?`, p.Conversation, turn).Scan(&recorded)
	if err != nil {
		return rev, false
	}
	return recorded, true
}

func modelRefusal(err error) string {
	if errors.Is(err, ErrModelChanged) {
		return "the conversation's model changed while this reply was starting: send your message again"
	}
	return "the conversation's model could not be checked: send your message again"
}

type choice struct {
	row      row
	shared   *sharedRow
	replaces *nodeRow
	free     bool
}

type refusal struct {
	text   string
	reason providers.Reason
}

func (s *Service) pick(ctx context.Context, p conversations.Principal, cli cliworker.CLI) (choice, string, error) {
	c, refused, err := s.pickRefusal(ctx, p, cli)
	return c, refused.text, err
}

func (s *Service) pickRefusal(ctx context.Context, p conversations.Principal, cli cliworker.CLI) (choice, refusal, error) {
	mode, err := s.modeOf(ctx, p.Workspace, p.User)
	if err != nil {
		return choice{}, refusal{}, err
	}
	var own []row
	if mode.usesOwn() {
		if own, err = s.own(ctx, p.User, cli); err != nil {
			return choice{}, refusal{}, err
		}
	}
	hadOwn := len(own) > 0
	var shared []sharedRow
	if mode.usesShared() {
		if shared, err = s.sharedAccounts(ctx, p.Workspace, cli); err != nil {
			return choice{}, refusal{}, err
		}
	}
	own = slices.DeleteFunc(own, func(r row) bool {
		return r.node != 0 && (fromAssistant(p) || !s.placeable(ctx, p.User, p.Workspace, r.node) || !s.computerHas(ctx, p.User, r.node, r.ref.cli))
	})
	if err := s.byQueue(ctx, p.User, own, shared); err != nil {
		return choice{}, refusal{}, err
	}
	for _, r := range own {
		if r.state == Connected {
			return choice{row: r}, refusal{}, nil
		}
	}
	unusable := ""
	if len(shared) > 0 {
		if unusable, _, err = s.sharedUnusable(ctx); err != nil {
			return choice{}, refusal{}, err
		}
		if unusable == "" {
			a := shared[0]
			r, err := s.usageRow(ctx, p.User, a)
			return choice{row: r, shared: &a}, refusal{}, err
		}
	}
	if len(own) > 0 {
		return choice{row: own[0]}, refusal{}, nil
	}
	if cli == cliworker.OpenCode && mode.usesOwn() && !hadOwn {
		return choice{row: row{ref: ref{cli: cli}, state: Connected, authMethod: openCodeFreeMethod}, free: true}, refusal{}, nil
	}
	switch {
	case unusable != "":
		return choice{}, refusal{"this workspace's shared account for " + cli.Name() + " can't be used: " + unusable, providers.ReasonCLISharedBroken}, nil
	case mode == SharedOnly:
		return choice{}, refusal{fmt.Sprintf("in this workspace, %s runs on the workspace's shared accounts only, and it has none: ask an admin to add one", cli.Name()), providers.ReasonCLISharedNone}, nil
	}
	return choice{}, refusal{fmt.Sprintf("%s isn't connected: connect it in Settings → Coding agents, then send the message again", cli.Name()), providers.ReasonCLINotConnected}, nil
}

type decision struct {
	c       choice
	notice  string
	refusal string
	reason  providers.Reason
	login   bool
}

func (s *Service) planStart(ctx context.Context, p conversations.Principal, cli cliworker.CLI) (startPlan, error) {
	c, refused, err := s.pickRefusal(ctx, p, cli)
	if err != nil {
		return startPlan{}, err
	}
	plan := startPlan{first: decision{c: c, refusal: refused.text, reason: refused.reason, login: c.shared == nil && c.row.state == Reconnect}}
	if refused.text != "" || plan.first.login || c.free || fromAssistant(p) {
		return plan, nil
	}
	on, err := s.switchingOn(ctx, p.User)
	if err != nil || !on {
		return plan, err
	}
	plan.candidates, err = s.candidates(ctx, p)
	if err != nil || len(plan.candidates) == 0 {
		return plan, err
	}
	plan.permit = func(c choice, cli cliworker.CLI, model string) bool {
		return s.permits(ctx, p.User, p.Workspace, c, cli, model)
	}
	plan.now = time.Now()
	plan.down = c.shared == nil && c.row.node != 0 && !s.nodeOnline(c.row.node)
	plan.last, err = s.lastSession(ctx, p.Conversation)
	return plan, err
}

func (d decision) allows(cli cliworker.CLI, model string) bool {
	return d.c.cli() == cli && (d.c.shared == nil || d.c.shared.Model == "" || d.c.shared.Model == model)
}

func (s *Service) RunnableModels(ctx context.Context, p conversations.Principal, cli cliworker.CLI, models []providers.ModelChoice) ([]providers.ModelChoice, error) {
	kept, _, err := s.runnableModels(ctx, p, cli, models, s.availability(ctx))
	return kept, err
}

func (s *Service) RunnableChoices(ctx context.Context, p conversations.Principal, all []providers.Choice, stop func(providers.Choice) bool) ([]providers.Choice, error) {
	onServer := s.availability(ctx)
	out := make([]providers.Choice, 0, len(all))
	for _, c := range all {
		if c.Scope == providers.ScopeCLI {
			models, via, err := s.runnableModels(ctx, p, cliOf(c), c.Models, onServer)
			if err != nil {
				return nil, err
			}
			if len(models) == 0 {
				continue
			}
			c.Models, c.Via = models, via
		}
		if c.Scope == providers.ScopeComputer && c.State != providers.StateReady {
			continue
		}
		out = append(out, c)
		if stop != nil && stop(c) {
			break
		}
	}
	return out, nil
}

func (s *Service) Readiness(ctx context.Context, workspace, user int64, all []providers.Choice) ([]providers.Choice, error) {
	p := conversations.Principal{Workspace: workspace, User: user}
	onServer := s.availability(ctx)
	out := make([]providers.Choice, len(all))
	for i, c := range all {
		verdict, via, err := s.verdictOf(ctx, p, cliOf(c), onServer)
		if err != nil {
			return nil, err
		}
		out[i] = c.With(verdict)
		out[i].Via = via
	}
	return out, nil
}

func cliOf(c providers.Choice) cliworker.CLI {
	return cliworker.CLI(strings.TrimPrefix(c.Provider, providers.CLIProviderPrefix))
}

func (s *Service) runnableModels(ctx context.Context, p conversations.Principal, cli cliworker.CLI, models []providers.ModelChoice, onServer *availability) ([]providers.ModelChoice, providers.Via, error) {
	verdict, via, err := s.verdictOf(ctx, p, cli, onServer)
	if err != nil {
		return nil, "", err
	}
	var kept []providers.ModelChoice
	for _, m := range models {
		if verdict(m).Runs() {
			kept = append(kept, m)
		}
	}
	return kept, via, nil
}

func always(v providers.Verdict) func(providers.ModelChoice) providers.Verdict {
	return func(providers.ModelChoice) providers.Verdict { return v }
}

func unavailable(reason providers.Reason) func(providers.ModelChoice) providers.Verdict {
	return always(providers.Verdict{State: providers.StateUnavailable, Reason: reason})
}

func needsSetup(reason providers.Reason) func(providers.ModelChoice) providers.Verdict {
	return always(providers.Verdict{State: providers.StateNeedsSetup, Reason: reason})
}

func (s *Service) verdictOf(ctx context.Context, p conversations.Principal, cli cliworker.CLI, onServer *availability) (func(providers.ModelChoice) providers.Verdict, providers.Via, error) {
	usable := s.Usable(ctx)
	switch {
	case errors.Is(usable, ErrOff):
		return unavailable(providers.ReasonCLIOff), "", nil
	case errors.Is(usable, ErrNoBoundary) && s.nodes == nil:
		return unavailable(providers.ReasonCLINoBoundary), "", nil
	case usable != nil && !errors.Is(usable, ErrNoBoundary):
		return nil, "", usable
	}
	here := usable == nil && s.worker != nil && onServer.has(cli)
	switch {
	case s.worker == nil:
		return unavailable(providers.ReasonCLIOff), "", nil
	case s.nodes == nil && !here:
		return unavailable(providers.ReasonCLINotInstalled), "", nil
	}
	plan, err := s.planStart(ctx, p, cli)
	d := plan.first
	switch {
	case err != nil:
		return nil, "", err
	case d.refusal != "":
		return needsSetup(d.reason), "", nil
	case d.login:
		return needsSetup(providers.ReasonCLIReconnect), "", nil
	}
	return func(m providers.ModelChoice) providers.Verdict {
		d := plan.forModel(m.ID)
		if !here && (d.c.shared != nil || d.c.row.node == 0) {
			return providers.Verdict{State: providers.StateUnavailable, Reason: providers.ReasonCLIElsewhere}
		}
		if d.c.shared == nil && d.c.row.node != 0 && !s.nodeOnline(d.c.row.node) {
			return providers.Verdict{State: providers.StateUnavailable, Reason: providers.ReasonCLIComputerDown}
		}
		if d.allows(cli, m.ID) {
			return providers.Ready
		}
		return providers.Verdict{State: providers.StateUnavailable, Reason: providers.ReasonCLIModelPinned}
	}, plan.first.c.via(), nil
}

func (c choice) onFreeModels() bool { return c.free || c.row.authMethod == openCodeFreeMethod }

func (c choice) via() providers.Via {
	switch {
	case c.cli().NeedsContainer():
		return providers.ViaConsent
	case c.shared != nil:
		return providers.ViaSharedAccount
	case c.onFreeModels():
		return providers.ViaFreeModels
	}
	return ""
}

func (s *Service) accountOf(ctx context.Context, user int64, spec cliworker.TurnSpec) (row, bool, error) {
	if id := sharedOfSlot(spec.Slot); id != 0 {
		r, err := scanRow(s.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts WHERE user_id = ? AND shared_account_id = ?`, user, id))
		if errors.Is(err, sql.ErrNoRows) {
			return row{}, false, nil
		}
		return r, err == nil, err
	}
	return s.load(ctx, user, ref{spec.CLI, spec.Slot})
}

func sharedView(e cliworker.Event) cliworker.Event {
	const refused = "the provider refused the workspace's shared account: an admin should check its key"
	switch {
	case e.Type == cliworker.EventLoginRequired:
		e.Type, e.Text = cliworker.EventNotice, refused
	case e.Type == cliworker.EventDone && e.Status == cliworker.StatusLoginRequired:
		e.Status, e.Text = cliworker.StatusFailed, refused
	}
	return e
}

func (s *Service) seen(spec cliworker.TurnSpec, e cliworker.Event) cliworker.Event {
	if e.Type == cliworker.EventDone {
		s.endTurn(spec.ID)
		s.retirePin(spec.ID)
	}
	if !spec.Slot.Shared() {
		return e
	}
	return sharedView(e)
}

type pinClaim struct {
	prior    pin
	had      bool
	live     bool
	replaced bool
}

func (s *Service) claimPin(id string, at pin) pinClaim {
	s.mu.Lock()
	defer s.mu.Unlock()
	prior, had := s.pins[id]
	_, ended := s.pinEnds[id]
	switch {
	case !had:
		s.pins[id] = at
		return pinClaim{}
	case !ended:
		return pinClaim{prior: prior, had: true, live: true}
	}
	s.pins[id] = at
	delete(s.pinEnds, id)
	return pinClaim{prior: prior, had: true, replaced: prior != at}
}

func (s *Service) finishStart(id string, c pinClaim, attached bool, err error) {
	if c.live {
		return
	}
	clash := errors.Is(err, cliworker.ErrTurnClash)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case c.replaced && (attached || clash):
		s.pins[id] = c.prior
		s.pinEnds[id] = time.Now()
	case !c.had && clash:
		delete(s.pins, id)
		delete(s.fundings, id)
	case err != nil:
		s.pinEnds[id] = time.Now()
	}
}

func (s *Service) retirePin(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	delete(s.limitTurns, id)
	if _, ok := s.pins[id]; ok {
		s.pinEnds[id] = now
	}
	for turn, at := range s.pinEnds {
		if now.Sub(at) > pinRetention {
			delete(s.pinEnds, turn)
			delete(s.pins, turn)
			delete(s.fundings, turn)
		}
	}
}

func (s *Service) turnPin(ctx context.Context, user int64, spec cliworker.TurnSpec) pin {
	s.mu.Lock()
	at, ok := s.pins[spec.ID]
	s.mu.Unlock()
	if ok {
		return at
	}
	acct, found, err := s.accountOf(ctx, user, spec)
	if err != nil || !found || acct.node != 0 {
		if row, ok, err := s.nodeRowOf(ctx, user, spec.ID); err == nil && ok {
			return row.pin()
		}
		return pin{}
	}
	return acct.pin()
}

func (s *Service) recordEvent(ctx context.Context, p conversations.Principal, at pin, turn string, e cliworker.Event) {
	if at.account == 0 {
		return
	}
	switch {
	case e.Type == cliworker.EventSession:
		if err := s.useSession(ctx, p.Conversation, at, e.Session); err != nil {
			slog.Error("cli turn: recording a session", "conversation", p.Conversation, "err", err)
		} else if hash, ok := s.expectedSkills(turn); ok {
			if err := s.recordSkills(ctx, p.Conversation, at, e.Session, hash); err != nil {
				slog.Error("cli turn: recording the skills a session was told", "conversation", p.Conversation, "err", err)
			}
		}
	case e.Type == cliworker.EventUsage && len(e.Limits) > 0:
		if err := s.recordTurnLimits(ctx, turn, at, e); err != nil {
			slog.Error("cli turn: recording usage limits", "account", at.account, "err", err)
		}
	case e.Type == cliworker.EventLoginRequired:
		if err := s.setReconnect(ctx, at); err != nil {
			slog.Error("cli turn: marking a login for Reconnect", "account", at.account, "err", err)
		}
	}
}

func (s *Service) drain(ctx context.Context, p conversations.Principal, t Turn, seen int, at pin, res passed) (over bool) {
	defer func() {
		if t.Spec().Proxy != nil {
			s.mu.Lock()
			delete(s.proxyLimited, t.Spec().ID)
			s.mu.Unlock()
		}
	}()
	defer s.endFiles(p.Conversation)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	go func() {
		select {
		case <-s.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	for failures := 0; ; {
		events, done, err := t.Wait(ctx, seen)
		if err != nil {
			if errors.Is(err, errTurnLost) {
				return true
			}
			if failures++; failures > 5 || ctx.Err() != nil {
				return false
			}
			select {
			case <-ctx.Done():
				return false
			case <-time.After(s.drainEvery):
			}
			continue
		}
		failures = 0
		for _, e := range events {
			seen = e.Seq
			e = s.seen(t.Spec(), e)
			s.recordEvent(ctx, p, at, t.Spec().ID, e)
			res.count(e)
			if e.Type == cliworker.EventDone {
				s.recordTokens(ctx, p, t, res)
				s.finishFiles(ctx, p, t.Spec())
			}
		}
		if done {
			return true
		}
	}
}

func (s *Service) handleStop(w http.ResponseWriter, r *http.Request, p conversations.Principal) {
	var req struct {
		Turn string `json:"turn"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if !turnIDPattern.MatchString(req.Turn) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "turn is required")
		return
	}
	id := fmt.Sprintf("c%d-%s", p.Conversation, req.Turn)
	s.markStopped(id)
	governed, err := s.stopOrRemember(r.Context(), p.Conversation, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	var failure error
	ran := false
	for n := 0; n <= maxSwitches; n++ {
		found, err := s.stopSegment(context.WithoutCancel(r.Context()), p, chainID(id, n))
		ran = ran || found
		if err != nil && failure == nil {
			failure = err
		}
	}
	if ran && !governed {
		s.dropEarlyStop(r.Context(), id)
	}
	if governed {
		s.settleNow(id)
	}
	if failure != nil {
		workerError(w, r, ref{}, failure)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var (
	waitPoll = 5 * time.Second
	waitFor  = 50 * time.Second
)

func (s *Service) handleWait(w http.ResponseWriter, r *http.Request, p conversations.Principal) {
	var req struct {
		CLI     cliworker.CLI `json:"cli"`
		Account string        `json:"account"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if !req.CLI.Runs() {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "unknown CLI")
		return
	}
	deadline := time.Now().Add(waitFor)
	for {
		state, err := s.waitState(r.Context(), p, req.CLI, req.Account)
		if err != nil {
			if r.Context().Err() == nil {
				serverError(w, r, err)
			}
			return
		}
		if state == Connected || time.Now().After(deadline) {
			writeJSON(w, http.StatusOK, map[string]State{"state": state})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.accountChanged():
		case <-time.After(waitPoll):
		}
	}
}

func (s *Service) waitState(ctx context.Context, p conversations.Principal, cli cliworker.CLI, selection string) (State, error) {
	if selection != "" {
		return s.selectedState(ctx, p, cli, selection)
	}
	c, refusal, err := s.pick(ctx, p, cli)
	switch {
	case err != nil:
		return Disconnected, err
	case refusal != "":
		return Disconnected, nil
	case c.shared != nil:
		return Connected, nil
	}
	return c.row.state, nil
}

func knownModel(cli cliworker.CLI, model string) bool {
	for _, m := range Models[cli] {
		if m == model {
			return true
		}
	}
	return false
}

func quoteAtSigns(text string) string {
	var b strings.Builder
	before := ' '
	for i, r := range text {
		if r == '@' && before != '\\' && before != '_' && !unicode.IsLetter(before) && !unicode.IsNumber(before) {
			b.WriteByte('\\')
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		b.WriteString(text[i : i+size])
		before = r
	}
	return b.String()
}

func handOff(history []historyEntry, prompt string) string {
	var lines []string
	size := 0
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		if h.Role != "user" && h.Role != "assistant" {
			continue
		}
		text := strings.TrimSpace(h.Text)
		if text == "" {
			continue
		}
		line := h.Role + ": " + text
		if size+len(line) > maxHandOff {
			break
		}
		size += len(line) + 1
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return prompt
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	before, note := strings.Join(lines, "\n"), ""
	if strings.Contains(before, `\@`) {
		note = "\n\n" + `In the conversation above, \@ stands for a plain at sign.`
	}
	return "Earlier in this conversation the user worked with another agent. The conversation so far:\n\n" +
		before + note + "\n\nThe user's new message:\n\n" + prompt
}

func (s *Service) session(ctx context.Context, conversation int64, at pin) (string, bool, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT session_id FROM cli_sessions WHERE conversation_id = ? AND account_id = ? AND generation = ?`,
		conversation, at.account, at.generation).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

func (s *Service) useSession(ctx context.Context, conversation int64, at pin, session string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO cli_sessions (conversation_id, account_id, session_id, used, generation)
		SELECT ?, a.id, ?, (SELECT coalesce(max(used), 0) + 1 FROM cli_sessions WHERE conversation_id = ?), a.generation
		FROM cli_accounts a WHERE a.id = ? AND a.generation = ?
		ON CONFLICT (conversation_id, account_id) DO UPDATE SET session_id = excluded.session_id, used = excluded.used,
			guidance_confirmed = CASE WHEN cli_sessions.generation = excluded.generation AND cli_sessions.session_id = excluded.session_id THEN cli_sessions.guidance_confirmed ELSE 0 END,
			skills_hash = CASE WHEN cli_sessions.generation = excluded.generation AND cli_sessions.session_id = excluded.session_id THEN cli_sessions.skills_hash ELSE '' END,
			generation = excluded.generation`,
		conversation, session, conversation, at.account, at.generation)
	return err
}

const startBusyTries = 3

func whileBusy(ctx context.Context, write func() error) error {
	err := write()
	for try := 1; try < startBusyTries && db.IsBusy(err) && ctx.Err() == nil; try++ {
		err = write()
	}
	return err
}

func (s *Service) lastSession(ctx context.Context, conversation int64) (pin, error) {
	var at pin
	err := s.db.QueryRowContext(ctx, `SELECT account_id, generation FROM cli_sessions WHERE conversation_id = ?
		ORDER BY used DESC LIMIT 1`, conversation).Scan(&at.account, &at.generation)
	if errors.Is(err, sql.ErrNoRows) {
		return pin{}, nil
	}
	return at, err
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type eventWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	started bool
	failed  bool
}

func newEventWriter(w http.ResponseWriter) *eventWriter {
	f, _ := w.(http.Flusher)
	return &eventWriter{w: w, flusher: f}
}

func (o *eventWriter) write(e any) bool {
	if o.failed {
		return false
	}
	if !o.started {
		o.w.Header().Set("Content-Type", "application/x-ndjson")
		o.w.WriteHeader(http.StatusOK)
		o.started = true
	}
	b, err := json.Marshal(e)
	if err == nil {
		_, err = o.w.Write(append(b, '\n'))
	}
	if err != nil {
		o.failed = true
		return false
	}
	if o.flusher != nil {
		o.flusher.Flush()
	}
	return true
}

func (s *Service) conversationPermissions(ctx context.Context, conversation int64) (cliworker.Permissions, error) {
	var v string
	var workspace int64
	err := s.db.QueryRowContext(ctx, `SELECT cli_permissions, workspace_id FROM conversations WHERE id = ?`, conversation).Scan(&v, &workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return cliworker.Ask, nil
	}
	if err != nil {
		return "", err
	}
	if v != string(cliworker.AllowAll) {
		return cliworker.Ask, nil
	}
	if s.allowAllCapped(ctx, workspace) {
		return cliworker.Ask, nil
	}
	return cliworker.AllowAll, nil
}

func (s *Service) capPermissions(ctx context.Context, workspace int64, chosen string) (string, error) {
	if s.policy == nil {
		return agentpolicy.PermissionsAsk, agentpolicy.ErrNoPolicy
	}
	return s.policy.CapPermissions(ctx, workspace, chosen)
}

func (s *Service) allowAllCapped(ctx context.Context, workspace int64) bool {
	effective, err := s.capPermissions(ctx, workspace, agentpolicy.PermissionsAllowAll)
	return err != nil || effective != agentpolicy.PermissionsAllowAll
}

func (s *Service) conversationEffort(ctx context.Context, conversation int64, cli cliworker.CLI) (cliworker.Effort, error) {
	if !cli.SupportsEffort() {
		return "", nil
	}
	var v sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT effort FROM conversations WHERE id = ?`, conversation).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if e := cliworker.Effort(v.String); e.Valid() {
		return e, nil
	}
	return "", nil
}

func (s *Service) stopSegment(ctx context.Context, p conversations.Principal, seg string) (found bool, err error) {
	row, found, err := s.nodeRowOf(ctx, p.User, seg)
	if err != nil {
		return false, err
	}
	if found {
		if err := s.stopNodeRow(ctx, row); err != nil {
			return true, err
		}
		slog.InfoContext(ctx, "cli turn stopped", "conversation", p.Conversation, "turn", seg)
		return true, nil
	}
	t, ok, err := s.worker.FindTurn(p.User, seg)
	if err != nil || !ok || t.Spec().User != p.User || t.Spec().Conversation != p.Conversation {
		return false, err
	}
	if err := s.placed().StopTurn(ctx, p.User, seg); err != nil {
		return true, err
	}
	slog.InfoContext(ctx, "cli turn stopped", "conversation", p.Conversation, "turn", seg)
	return true, nil
}

func capPrompt(note, prompt string) string {
	if len(note) > maxPromptBytes {
		end := maxPromptBytes
		for end > 0 && !utf8.RuneStart(note[end]) {
			end--
		}
		return note[:end]
	}
	if room := maxPromptBytes - len(note); len(prompt) > room {
		prompt = prompt[len(prompt)-room:]
		for len(prompt) > 0 && (!utf8.RuneStart(prompt[0]) || prompt[0] == '@') {
			prompt = prompt[1:]
		}
	}
	return note + prompt
}
