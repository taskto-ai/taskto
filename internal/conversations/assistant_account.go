package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/notifications"
)

const maxAccountLen = 64

type AssistantAccount struct {
	Account   string `json:"account"`
	CLI       string `json:"cli"`
	Available bool   `json:"available"`
}

type AssistantAccounts struct {
	Accounts []AssistantAccount `json:"accounts"`
}

type AssistantSwitch struct {
	Conversation int64  `json:"conversation_id"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Account      string `json:"account"`
}

type switchRequest struct {
	Action       string `json:"action"`
	Conversation int64  `json:"conversation,string"`
	Revision     int64  `json:"model_revision,string"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Account      string `json:"account"`
	FromProvider string `json:"from_provider"`
	FromModel    string `json:"from_model"`
}

func (r switchRequest) ref() agentrt.ModelRef {
	return agentrt.ModelRef{Provider: r.Provider, ModelID: r.Model, Account: r.Account}
}

var errSwitchEnded = apierr.New(http.StatusConflict, apierr.CodeAssistantSwitchEnded, "the switch was not made: the assistant can ask again")

var errConversationWorks = apierr.New(http.StatusConflict, apierr.CodeConversationBusy, "the conversation is working: wait for it to finish")

func (s *Service) AssistantAccounts(ctx context.Context, a auth.AssistantClient) (AssistantAccounts, error) {
	if !a.Token.Assistant.ProposesAccounts() || s.assistantCLIs.admit == nil {
		return AssistantAccounts{}, auth.ErrTokenInvalid
	}
	accounts, err := s.assistantCLIs.admit.AssistantAccounts(ctx, Principal{Workspace: a.Token.WorkspaceID, User: a.User})
	if accounts == nil {
		accounts = []AssistantAccount{}
	}
	return AssistantAccounts{Accounts: accounts}, err
}

func (s *Service) AssistantSwitch(ctx context.Context, a auth.AssistantClient, in AssistantSwitch) (AssistantResult, error) {
	if !a.Token.Assistant.ProposesAccounts() {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	req := switchRequest{Action: notifications.ActionSwitchAccount, Conversation: in.Conversation, Provider: in.Provider, Model: in.Model, Account: in.Account}
	if in.Conversation <= 0 || in.Account == "" || len(in.Account) > maxAccountLen || in.Model == "" || len(in.Model) > maxRefLen || assistantCLI(in.Provider) == "" {
		return AssistantResult{}, ErrAssistantRequest
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return AssistantResult{}, err
	}
	unlock, err := s.lockOrigin(ctx, conversationLock(in.Conversation))
	if err != nil {
		return AssistantResult{}, err
	}
	defer unlock()
	p, model, err := s.idleAssistantCLI(ctx, a, rt, in.Conversation)
	if err != nil {
		return AssistantResult{}, err
	}
	if err := s.settleSwitch(ctx, a, in.Conversation, model.ModelRef); err != nil {
		return AssistantResult{}, err
	}
	if model.Provider == req.Provider && model.Account == req.Account {
		return AssistantResult{}, ErrAssistantRequest
	}
	if err := s.admitSwitch(ctx, p, req); err != nil {
		return AssistantResult{}, err
	}
	req.Revision, req.FromProvider, req.FromModel = model.Revision, model.Provider, model.ModelID
	return s.queueSwitch(ctx, a, req)
}

func (s *Service) idleAssistantCLI(ctx context.Context, a auth.AssistantClient, rt Runtime, id int64) (Principal, agentrt.ModelState, error) {
	p, err := s.AssistantCLIPrincipal(ctx, id)
	if err != nil {
		return Principal{}, agentrt.ModelState{}, err
	}
	if p.User != a.User || p.Assistant.Token != a.Token.ID || p.Assistant.Revision != a.Token.ScopeRevision {
		return Principal{}, agentrt.ModelState{}, ErrGone
	}
	busy, err := rt.Busy(ctx, p.AgentConversation)
	if err != nil {
		return Principal{}, agentrt.ModelState{}, runtimeError(ctx, err)
	}
	if busy {
		return Principal{}, agentrt.ModelState{}, errConversationWorks
	}
	model, err := rt.Model(ctx, p.AgentConversation)
	if err != nil {
		return Principal{}, agentrt.ModelState{}, runtimeError(ctx, err)
	}
	return p, model, nil
}

func (s *Service) admitSwitch(ctx context.Context, p Principal, req switchRequest) error {
	if err := s.assistantModel(ctx, p.User, p.Workspace, req.Provider, req.Model); err != nil {
		return err
	}
	if s.assistantCLIs.admit == nil {
		return ErrAssistantRequest
	}
	p.Assistant.CLI = assistantCLI(req.Provider)
	return s.assistantCLIs.admit.AdmitAssistantCLI(ctx, p, req.ref(), false)
}

func (s *Service) queueSwitch(ctx context.Context, a auth.AssistantClient, req switchRequest) (AssistantResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AssistantResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	const mine = ` token_id=?1 AND state IN ('pending','starting') AND json_extract(request,'$.action')=?2 AND json_extract(request,'$.conversation')=CAST(?3 AS TEXT)`
	if _, err := tx.ExecContext(ctx, `DELETE FROM assistant_starts WHERE`+mine+` AND (json_extract(request,'$.model_revision')<>CAST(?4 AS TEXT)
 OR expires_at<=strftime('%Y-%m-%dT%H:%M:%fZ','now'))`, a.Token.ID, req.Action, req.Conversation, req.Revision); err != nil {
		return AssistantResult{}, err
	}
	var waiting bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM assistant_starts WHERE`+mine+`)`, a.Token.ID, req.Action, req.Conversation).Scan(&waiting); err != nil {
		return AssistantResult{}, err
	}
	if waiting {
		return AssistantResult{}, ErrAssistantRequest
	}
	out, err := QueueAssistantRequest(ctx, tx, a, req)
	if err != nil {
		return AssistantResult{}, err
	}
	return out, tx.Commit()
}

func (s *Service) acceptSwitch(ctx context.Context, a auth.AssistantClient, request int64, raw string) error {
	var req switchRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return err
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return err
	}
	release, err := s.gate.Use(ctx, req.Conversation)
	if err != nil {
		return err
	}
	defer release()
	unlock, err := s.lockOrigin(ctx, conversationLock(req.Conversation))
	if err != nil {
		return err
	}
	defer unlock()
	waitCtx, stopWaiting := context.WithTimeout(ctx, s.modelWait)
	done, err := s.holdModel(waitCtx, req.Conversation)
	stopWaiting()
	if err != nil {
		return errConversationWorks
	}
	defer done()
	p, model, err := s.idleAssistantCLI(ctx, a, rt, req.Conversation)
	if err != nil {
		return err
	}
	if model.Revision != req.Revision {
		return errors.Join(errSwitchEnded, s.endSwitch(ctx, a, request, "pending", "failed"))
	}
	if err := s.admitSwitch(ctx, p, req); err != nil {
		return err
	}
	if err := s.claimSwitch(ctx, a, request); err != nil {
		return err
	}
	save := context.WithoutCancel(ctx)
	setCtx, stopSetting := context.WithTimeout(save, s.putBackLimit)
	_, err = rt.SetModel(setCtx, p.AgentConversation, req.Revision, req.ref())
	stopSetting()
	if err != nil && definitelyRefused(err) {
		return errors.Join(runtimeError(ctx, err), s.endSwitch(save, a, request, "starting", "pending"))
	}
	if err != nil {
		readCtx, stopReading := context.WithTimeout(save, s.putBackLimit)
		now, readErr := rt.Model(readCtx, p.AgentConversation)
		stopReading()
		if readErr != nil || now.ModelRef != req.ref() {
			return errors.Join(errSwitchEnded, s.finishSwitch(save, a, request, req, false))
		}
	}
	return s.finishSwitch(save, a, request, req, true)
}

func (s *Service) settleSwitch(ctx context.Context, a auth.AssistantClient, conversation int64, now agentrt.ModelRef) error {
	var id int64
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT id,request FROM assistant_starts WHERE token_id=? AND state='starting'
 AND json_extract(request,'$.action')=? AND json_extract(request,'$.conversation')=CAST(? AS TEXT)`, a.Token.ID, notifications.ActionSwitchAccount, conversation).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var req switchRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return err
	}
	return s.finishSwitch(ctx, a, id, req, now == req.ref())
}

func (s *Service) claimSwitch(ctx context.Context, a auth.AssistantClient, request int64) error {
	return s.underAssistant(ctx, a, func(tx *sql.Tx) error {
		var id int64
		return tx.QueryRowContext(ctx, `UPDATE assistant_starts AS r SET state='starting' FROM access_tokens t
 WHERE t.id=r.token_id AND r.id=? AND r.token_id=? AND r.revision=? AND r.state='pending' AND r.expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now')
 AND `+notifications.AssistantSwitchSQL(`t`, `r`)+` RETURNING id`, request, a.Token.ID, a.Token.ScopeRevision).Scan(&id)
	})
}

func (s *Service) endSwitch(ctx context.Context, a auth.AssistantClient, request int64, from, to string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE assistant_starts SET state=?1,request=CASE WHEN ?1='pending' THEN request END WHERE id=?2 AND token_id=?3 AND state=?4`, to, request, a.Token.ID, from)
	return err
}

func (s *Service) finishSwitch(ctx context.Context, a auth.AssistantClient, request int64, req switchRequest, applied bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	state := "failed"
	if applied {
		state = "started"
		if _, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET accepted_cli=? WHERE conversation_id=? AND token_id=? AND accepted_cli IS NOT NULL`,
			assistantCLI(req.Provider), req.Conversation, a.Token.ID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET state=?,request=NULL WHERE id=? AND token_id=? AND state='starting'`, state, request, a.Token.ID); err != nil {
		return err
	}
	if err := recordDecision(ctx, tx, a.Token, decisionDetails(true, request, 0, assistantCLI(req.Provider), req.Account, req.Action)); err != nil {
		return err
	}
	return tx.Commit()
}

func recordDecision(ctx context.Context, tx *sql.Tx, t auth.Token, d audit.Details) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: t.WorkspaceID, Action: audit.AssistantRequestDecided, TargetType: audit.TargetAccessToken, Target: t.ID, Details: d})
}
