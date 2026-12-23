package cliaccounts

import (
	"context"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

type AssistantPrincipals interface {
	AssistantCLIPrincipal(ctx context.Context, conversation int64) (conversations.Principal, error)
}

func (s *Service) SetAssistantPrincipals(a AssistantPrincipals) { s.assistants = a }

func fromAssistant(p conversations.Principal) bool {
	return p.Assistant != conversations.AssistantCLITurn{}
}

func (s *Service) principalNow(ctx context.Context, conversation int64, assistant bool) (conversations.Principal, error) {
	if !assistant {
		return conversations.PrincipalOf(ctx, s.db, conversation)
	}
	if s.assistants == nil {
		return conversations.Principal{}, conversations.ErrInactive
	}
	return s.assistants.AssistantCLIPrincipal(ctx, conversation)
}

var (
	errAssistantBoundary = errors.New("a connected assistant runs a coding CLI only on this server's CLI worker container")
	errAssistantOtherCLI = errors.New("the owner accepted this conversation for another coding CLI")
	errAssistantCantAsk  = errors.New("a connected assistant can't use this CLI: it can't ask before every action")
	errAssistantComputer = errors.New("a connected assistant never runs a coding CLI on a paired computer")
	errAssistantBusy     = errors.New(conversations.ErrAssistantCLIBusy.Msg)
)

func (s *Service) assistantMay(p conversations.Principal, cli cliworker.CLI) error {
	switch {
	case s.mode != Container:
		return errAssistantBoundary
	case !cli.AsksFirst():
		return errAssistantCantAsk
	case p.Assistant.CLI != string(cli):
		return errAssistantOtherCLI
	}
	return nil
}

func assistantChoice(p conversations.Principal, c choice) error {
	if fromAssistant(p) && c.shared == nil && c.row.node != 0 {
		return errAssistantComputer
	}
	return nil
}

func assistantUnavailable(why string) error {
	return apierr.New(http.StatusConflict, apierr.CodeAssistantCLIUnavailable, why)
}

func (s *Service) AdmitAssistantCLI(ctx context.Context, p conversations.Principal, model string, starting bool) error {
	cli := cliworker.CLI(p.Assistant.CLI)
	if err := s.assistantMay(p, cli); err != nil {
		return assistantUnavailable(err.Error())
	}
	if !knownModel(cli, model) {
		return assistantUnavailable("the CLI doesn't offer this model")
	}
	if s.policy == nil {
		return agentpolicy.ErrNoPolicy
	}
	external, err := s.policy.Admit(ctx, agentpolicy.Request{Workspace: p.Workspace, Kind: agentpolicy.KindToolCall, Class: string(agenttools.ClassExternal)})
	if err != nil {
		return err
	}
	if !external.Allowed {
		agentpolicy.Refused(ctx, s.policy, p.Workspace, p.User, external.Reason)
		return apierr.New(http.StatusForbidden, apierr.CodeAgentToolDenied, errToolDenied.Error(), apierr.Params{"class": string(agenttools.ClassExternal)})
	}
	if ok, err := s.cliAvailable(ctx, cli); err != nil {
		return err
	} else if !ok {
		return assistantUnavailable(cli.Name() + " is not installed on this server")
	}
	d, err := s.turnDecision(ctx, p, turnRequest{CLI: cli, Model: model})
	switch {
	case err != nil:
		return err
	case d.refusal != "":
		return assistantUnavailable(d.refusal)
	case d.login:
		return assistantUnavailable(cli.Name() + " needs you to sign in again")
	}
	if err := assistantChoice(p, d.c); err != nil {
		return assistantUnavailable(err.Error())
	}
	if err := s.admitChoice(ctx, p.User, p.Workspace, d.c, cli, model); err != nil {
		return err
	}
	if starting {
		if err := s.assistantIdle(ctx, p, ""); errors.Is(err, errAssistantBusy) {
			return conversations.ErrAssistantCLIBusy
		} else if err != nil {
			return err
		}
	}
	held, err := s.reserveTurn(ctx, p, d.c, cli, model)
	if err != nil {
		return err
	}
	held.Release(ctx)
	return nil
}

type assistantRun struct {
	conversation int64
	turn         string
}

func (s *Service) assistantRuns(ctx context.Context, token int64) ([]assistantRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT conversation_id, cli_turn FROM assistant_starts WHERE token_id = ? AND cli_turn IS NOT NULL AND conversation_id IS NOT NULL`, token)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []assistantRun
	for rows.Next() {
		var r assistantRun
		if err := rows.Scan(&r.conversation, &r.turn); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) assistantIdle(ctx context.Context, p conversations.Principal, turn string) error {
	runs, err := s.assistantRuns(ctx, p.Assistant.Token)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.turn == turn || turn == "" && r.conversation == p.Conversation {
			continue
		}
		t, found, err := s.worker.FindTurn(p.User, r.turn)
		if err != nil {
			return err
		}
		if found && !t.Over() {
			return errAssistantBusy
		}
	}
	return nil
}

func (s *Service) startFirst(ctx context.Context, p conversations.Principal, req turnRequest, id string, c choice, note string) (Turn, error) {
	if !fromAssistant(p) {
		return s.start(ctx, p, req, id, c, note)
	}
	defer s.lockAssistant(p.Assistant.Token)()
	if err := s.assistantIdle(ctx, p, id); err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE assistant_starts SET cli_turn = ? WHERE conversation_id = ? AND token_id = ?`, id, p.Conversation, p.Assistant.Token)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, errors.Join(err, conversations.ErrInactive)
	}
	return s.start(ctx, p, req, id, c, note)
}

func (s *Service) lockAssistant(token int64) func() {
	return s.lockAccount(watchKey{user: token, ref: ref{cli: "assistant"}})
}
