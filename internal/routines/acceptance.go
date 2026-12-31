package routines

import (
	"context"
	"database/sql"
	"net/http"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type LoginCheck func(context.Context, *sql.Tx, int64, int64, string, string, string) (int64, bool, error)

func (s *Service) SetLoginCheck(check LoginCheck) { s.login = check }

var ErrAcceptance = apierr.New(http.StatusConflict, apierr.CodeRoutineAcceptance, "the owner must review the routine and login again")

func (s *Service) currentLogin(ctx context.Context, tx *sql.Tx, workspace, owner int64, m Model) (int64, error) {
	if s.login == nil || m.Account == "" || s.policy == nil {
		return 0, ErrModelCLI
	}
	login, ok, err := s.login(ctx, tx, workspace, owner, m.Provider, m.ModelID, m.Account)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrModelUnknown
	}
	policy := agentpolicy.On(s.policy, tx)
	if err = agentpolicy.CheckModel(ctx, policy, owner, workspace, agentpolicy.SourcePersonalCLI, m.Provider, m.ModelID); err != nil {
		if denied, ok := agentpolicy.AsDenied(err); ok {
			return 0, denied.API()
		}
		return 0, err
	}
	decision, err := policy.Admit(ctx, agentpolicy.Request{Workspace: workspace, User: owner, Kind: agentpolicy.KindToolCall, Class: "external"})
	if err != nil {
		return 0, err
	}
	if !decision.Allowed {
		return 0, (&agentpolicy.DeniedError{Reason: decision.Reason}).API()
	}
	return login, nil
}

func (s *Service) checkAcceptance(ctx context.Context, tx *sql.Tx, owner int64, r Routine) error {
	if r.Model.Account == "" {
		return nil
	}
	if r.AcceptedAt == nil || !r.acceptedLogin.Valid {
		return ErrAcceptance
	}
	if err := ownsIn(ctx, tx, r.WorkspaceID, owner, r.ID); err != nil {
		return err
	}
	login, err := s.currentLogin(ctx, tx, r.WorkspaceID, owner, r.Model)
	if err != nil {
		return err
	}
	if login != r.acceptedLogin.Int64 {
		return ErrAcceptance
	}
	return nil
}

func (s *Service) acceptCoding(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		owner, workspace := caller(req)
		id, ok := routineID(req)
		if !ok {
			fail(w, req, ErrNotFound)
			return
		}
		if _, token := auth.TokenFrom(ctx); token {
			fail(w, req, ErrNotFound)
			return
		}
		if err := s.Owns(ctx, workspace, owner, id); err != nil {
			fail(w, req, err)
			return
		}
		var body struct {
			Version int64 `json:"if_version"`
			Model   Model `json:"model"`
		}
		if !readJSON(w, req, &body) {
			return
		}
		var result Routine
		err := s.tx(ctx, func(tx *sql.Tx) error {
			if _, err := accounts.SessionSignIn(ctx, tx, req, owner); err != nil {
				return ErrNotFound
			}
			var err error
			result, err = s.accept(ctx, tx, workspace, owner, id, body.Version, body.Model)
			return err
		})
		if err != nil {
			fail(w, req, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Service) accept(ctx context.Context, tx *sql.Tx, workspace, owner, id, version int64, model Model) (Routine, error) {
	r, err := s.ownedRoutine(ctx, tx, workspace, owner, id)
	if err != nil {
		return Routine{}, err
	}
	if r.Version != version || r.Model != model {
		return Routine{}, ErrChanged
	}
	login, err := s.currentLogin(ctx, tx, workspace, owner, r.Model)
	if err != nil {
		return Routine{}, err
	}
	at := s.stamp()
	res, err := tx.ExecContext(ctx, `UPDATE routines SET accepted_at=?,accepted_by=?,accepted_login=?,updated_at=?,version=version+1 WHERE id=? AND version=? AND `+mine, at, owner, login, at, id, version, workspace, owner)
	if err != nil {
		return Routine{}, err
	}
	if err := affectedOne(res); err != nil {
		return Routine{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: owner, Action: audit.RoutineCodingAccepted, TargetType: audit.TargetRoutine, Target: id, Details: audit.Details{"version": version}}); err != nil {
		return Routine{}, err
	}
	accepted, err := s.find(ctx, tx, workspace, owner, id)
	if err != nil {
		return Routine{}, err
	}
	return accepted, s.oweStops(ctx, tx, accepted)
}

func (s *Service) canStart(ctx context.Context, tx *sql.Tx, owner int64, r Routine) error {
	if r.Model.Account == "" {
		return nil
	}
	return s.checkAcceptance(ctx, tx, owner, r)
}

func (s *Service) checkScheduled(ctx context.Context, owner int64, r Routine) (string, error) {
	if r.Model.Account == "" {
		return "", nil
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		current, err := s.ownedRoutine(ctx, tx, r.WorkspaceID, owner, r.ID)
		if err != nil {
			return err
		}
		if current.Version != r.Version {
			return ErrChanged
		}
		return s.canStart(ctx, tx, owner, current)
	})
	if code, refused := refusalCode(err); refused {
		return code, nil
	}
	return "", err
}
