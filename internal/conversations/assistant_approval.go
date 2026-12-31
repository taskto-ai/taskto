package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/notifications"
)

func (s *Service) askAssistant(ctx context.Context, a auth.AssistantClient, p AssistantPrompt) (AssistantResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AssistantResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := QueueAssistantRequest(ctx, tx, a, p)
	if err != nil {
		return AssistantResult{}, err
	}
	return out, tx.Commit()
}

func QueueAssistantRequest(ctx context.Context, tx *sql.Tx, a auth.AssistantClient, request any) (AssistantResult, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return AssistantResult{}, err
	}
	if err := a.Check(ctx, tx); err != nil {
		return AssistantResult{}, err
	}
	t := a.Token
	_, err = tx.ExecContext(ctx, `DELETE FROM assistant_starts WHERE token_id=? AND conversation_id IS NULL AND expires_at<=strftime('%Y-%m-%dT%H:%M:%fZ','now')`, t.ID)
	if err != nil {
		return AssistantResult{}, err
	}
	out := AssistantResult{State: "pending"}
	err = tx.QueryRowContext(ctx, `INSERT INTO assistant_starts(token_id,revision,state,request)
 SELECT ?,?,'pending',? WHERE (SELECT count(*) FROM assistant_starts WHERE token_id=? AND state='pending')<20 RETURNING id`, t.ID, t.ScopeRevision, string(raw), t.ID).Scan(&out.Request)
	if err != nil {
		return AssistantResult{}, err
	}
	err = notifications.Add(ctx, tx, notifications.Notice{UserID: a.User, WorkspaceID: t.WorkspaceID, Kind: notifications.KindAssistantRequest, Ref: notifications.Ref{Approval: out.Request}})
	if err != nil {
		return AssistantResult{}, err
	}
	return out, nil
}

func (s *Service) AssistantStatus(ctx context.Context, a auth.AssistantClient, id int64) (AssistantResult, error) {
	out := AssistantResult{Request: id}
	err := s.db.QueryRowContext(ctx, `SELECT state,CASE WHEN state='started' THEN coalesce(conversation_id,0) ELSE 0 END
 FROM assistant_starts WHERE id=? AND token_id=? AND revision=? AND expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now')`, id, a.Token.ID, a.Token.ScopeRevision).Scan(&out.State, &out.Conversation)
	if err != nil {
		return out, err
	}
	out.Conversations, err = s.batchStatus(ctx, a, id)
	return out, err
}

func (s *Service) pendingAssistant(ctx context.Context, a auth.AssistantClient, id int64) (AssistantPrompt, bool, error) {
	var p struct {
		AssistantPrompt
		Batch string `json:"batch"`
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p.AssistantPrompt, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return p.AssistantPrompt, false, err
	}
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT request FROM assistant_starts WHERE id=? AND token_id=? AND revision=? AND state='pending'
 AND expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now')`, id, a.Token.ID, a.Token.ScopeRevision).Scan(&raw)
	if err != nil {
		return p.AssistantPrompt, false, err
	}
	err = json.Unmarshal([]byte(raw), &p)
	return p.AssistantPrompt, p.Batch != "", err
}

func (s *Service) declineAssistant(ctx context.Context, a auth.AssistantClient, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return err
	}
	t := a.Token
	var files int
	var provider, account, action string
	err = tx.QueryRowContext(ctx, `SELECT `+requestFiles+`,coalesce(json_extract(request,'$.provider'),''),coalesce(json_extract(request,'$.account'),''),coalesce(json_extract(request,'$.action'),'')
 FROM assistant_starts WHERE id=? AND token_id=?`, id, t.ID).Scan(&files, &provider, &account, &action)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET state='declined',request=NULL WHERE id=? AND token_id=? AND revision=? AND state='pending'
 AND expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now')`, id, t.ID, t.ScopeRevision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		if err == nil {
			err = sql.ErrNoRows
		}
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM assistant_batches WHERE start_id=? AND token_id=?`, id, t.ID); err != nil {
		return err
	}
	if err = recordDecision(ctx, tx, t, decisionDetails(false, id, files, assistantCLI(provider), account, action)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) assistantDecision(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		user, ws := caller(r)
		id, _ := strconv.ParseInt(r.PathValue("request"), 10, 64)
		var req struct {
			Accept *bool `json:"accept"`
		}
		if !apierr.ReadJSON(w, r, &req, 1024) {
			return
		}
		if req.Accept == nil {
			apierr.Write(w, 400, apierr.CodeBadRequest, "accept is required")
			return
		}
		a := auth.AssistantClient{Accounts: accounts, User: user}
		t := &a.Token
		t.WorkspaceID = ws
		var raw string
		err := s.db.QueryRowContext(ctx, `SELECT t.id,t.scope_revision,t.read_conversations,t.assistant,CASE WHEN json_extract(r.request,'$.action') IS NOT NULL THEN r.request ELSE '' END FROM assistant_starts r
 JOIN access_tokens t ON t.id=r.token_id AND t.scope_revision=r.revision WHERE r.id=? AND r.state='pending' AND t.user_id=? AND t.workspace_id=?
 AND (`+notifications.AssistantConversationSQL(`t`, `r`)+` OR `+notifications.AssistantSwitchSQL(`t`, `r`)+`)`, id, user, ws).Scan(&t.ID, &t.ScopeRevision, &t.ReadConversations, &t.Assistant, &raw)
		if err == nil && !*req.Accept {
			err = s.declineAssistant(ctx, a, id)
		}
		var p AssistantPrompt
		var batch bool
		if err == nil && *req.Accept && raw != "" {
			s.decideSwitch(w, r, a, id, raw)
			return
		}
		if err == nil && *req.Accept {
			p, batch, err = s.pendingAssistant(ctx, a, id)
		}
		if err == nil && batch {
			err = s.acceptBatch(ctx, a, id)
			if err == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, auth.ErrTokenInvalid) {
			apierr.Write(w, 404, apierr.CodeNotificationNotFound, "request unavailable")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		if !*req.Accept {
			w.WriteHeader(204)
			return
		}
		_, err = s.startAssistant(ctx, a, p, id, 0)
		if errors.Is(err, ErrAssistantFiles) {
			apierr.Write(w, http.StatusConflict, apierr.CodeAssistantRequestFiles, "an attached file is unavailable or has changed")
			return
		}
		if err != nil {
			if isCLIProvider(p.Provider) && writeAssistantCLIRefusal(w, err) {
				return
			}
			if ctx.Err() == nil {
				slog.WarnContext(ctx, "conversations: starting a conversation an assistant asked for", "request", id, "workspace", ws, "err", err)
			}
			apierr.Write(w, 503, apierr.CodeAgentNotReady, "could not start conversation")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) decideSwitch(w http.ResponseWriter, r *http.Request, a auth.AssistantClient, id int64, raw string) {
	err := s.acceptSwitch(r.Context(), a, id, raw)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, auth.ErrTokenInvalid), errors.Is(err, ErrGone), errors.Is(err, ErrInactive):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotificationNotFound, "request unavailable")
	case errors.Is(err, ErrAssistantRequest):
		apierr.Write(w, http.StatusConflict, apierr.CodeAssistantCLIUnavailable, "the account can't be used")
	case writeAssistantCLIRefusal(w, err):
	default:
		slog.WarnContext(r.Context(), "conversations: switching a conversation's account for an assistant", "err", err)
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeAgentNotReady, "could not switch the account")
	}
}
