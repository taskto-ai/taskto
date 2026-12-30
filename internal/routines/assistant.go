package routines

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
)

func (s Service) WithWriteGuard(check func(context.Context, *sql.Tx) error) *Service {
	s.writeGuard = check
	return &s
}

func (s *Service) beginWrite(ctx context.Context) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if s.writeGuard != nil {
		if err = s.writeGuard(ctx, tx); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	return tx, nil
}

type routineRequest struct {
	Action  string `json:"action"`
	Routine int64  `json:"routine,string"`
	Version int64  `json:"version,string"`
}

func (s *Service) RequestAction(ctx context.Context, a auth.AssistantClient, action string, id int64) (conversations.AssistantResult, error) {
	var out conversations.AssistantResult
	g := a.Token.Assistant
	if g == nil || !g.Routines || (action != "delete_routine" && (g.Open == "blocked" || (action != "activate_routine" && action != "run_routine"))) {
		return out, ErrNotFound
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		r, err := s.find(ctx, tx, a.Token.WorkspaceID, a.User, id)
		if err != nil {
			return err
		}
		if action != "delete_routine" {
			if err = s.canStart(ctx, tx, a.User, r); err != nil {
				return err
			}
		}
		out, err = conversations.QueueAssistantRequest(ctx, tx, a, routineRequest{Action: action, Routine: id, Version: r.Version})
		return err
	})
	return out, err
}

func (s *Service) routineDecision(accounts *auth.Service) http.HandlerFunc {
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
		err := s.decideRoutine(ctx, accounts, user, ws, id, *req.Accept)
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, auth.ErrTokenInvalid) {
			err = ErrNotFound
		}
		if err != nil {
			fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) decideRoutine(ctx context.Context, accounts *auth.Service, user, ws, id int64, accept bool) error {
	a := auth.AssistantClient{Accounts: accounts, User: user}
	t := &a.Token
	t.WorkspaceID = ws
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT t.id,t.scope_revision,t.read_conversations,t.assistant,r.request FROM assistant_starts r
 JOIN access_tokens t ON t.id=r.token_id AND t.scope_revision=r.revision WHERE r.id=? AND r.state='pending' AND t.user_id=? AND t.workspace_id=?
 AND json_extract(t.assistant,'$.routines')=1 AND json_extract(r.request,'$.routine') IS NOT NULL`, id, user, ws).Scan(&t.ID, &t.ScopeRevision, &t.ReadConversations, &t.Assistant, &raw)
	if err != nil {
		return err
	}
	var req routineRequest
	if err = json.Unmarshal([]byte(raw), &req); err != nil {
		return err
	}
	guarded := s.WithWriteGuard(func(ctx context.Context, tx *sql.Tx) error {
		if err := a.Check(ctx, tx); err != nil {
			return err
		}
		state := "declined"
		if accept {
			r, err := s.find(ctx, tx, ws, user, req.Routine)
			if err != nil {
				return err
			}
			if r.Version != req.Version {
				return ErrChanged
			}
			if req.Action != "delete_routine" && t.Assistant.Open == "blocked" {
				return ErrNotFound
			}
			state = "started"
		}
		res, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET state=?,request=NULL WHERE id=? AND token_id=? AND revision=? AND request=?
 AND state='pending' AND expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now')`, state, id, t.ID, t.ScopeRevision, raw)
		if err != nil {
			return err
		}
		if err := affectedOne(res); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: ws, Action: audit.AssistantRequestDecided, TargetType: audit.TargetAccessToken, Target: t.ID, Details: audit.Details{"accepted": accept, "request_id": id, "action": req.Action, "routine_id": req.Routine}})
	})
	if !accept {
		return guarded.tx(ctx, func(*sql.Tx) error { return nil })
	}
	switch req.Action {
	case "activate_routine":
		paused := false
		_, err = guarded.Update(ctx, ws, user, req.Routine, Patch{Paused: &paused, IfVersion: &req.Version})
	case "run_routine":
		_, err = guarded.RunApproved(ctx, ws, user, req.Routine, req.Version)
	case "delete_routine":
		err = guarded.Delete(ctx, ws, user, req.Routine)
	default:
		return ErrNotFound
	}
	return err
}
