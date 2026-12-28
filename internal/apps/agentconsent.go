package apps

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/agentpolicy"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/providers"
)

const (
	maxConsentProvider = 100
	maxConsentModel    = 200
)

type AppAgentConsent struct {
	Granted   bool    `json:"granted"`
	Provider  string  `json:"provider"`
	ModelID   string  `json:"model_id"`
	GrantedAt *string `json:"granted_at"`
}

type agentConsentBody struct {
	Provider string `json:"provider"`
	ModelID  string `json:"model_id"`
}

func plainName(s string, max int) bool {
	return s != "" && utf8.RuneCountInString(s) <= max && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

func (s *Service) checkConsentModel(ctx context.Context, tx *sql.Tx, sp access.Space, user int64, b agentConsentBody, refused *agentpolicy.Reason) error {
	if !plainName(b.Provider, maxConsentProvider) || !plainName(b.ModelID, maxConsentModel) {
		return invalidf("provider and model_id are each up to %d and %d characters, with no spaces", maxConsentProvider, maxConsentModel)
	}
	if strings.HasPrefix(b.Provider, providers.CLIProviderPrefix) {
		return invalidAs(apierr.CodeAppAgentModelCLI, nil,
			"an app's agent turns run with nobody to answer a prompt, and a subscription login is for one person's own use: choose a model of a provider account")
	}
	if providers.IsComputer(b.Provider) {
		return invalidAs(apierr.CodeAppAgentModelComputer, nil,
			"an app's author writes the prompt of its agent turns, so they don't run on a model on your computer: choose a model of a provider account")
	}
	err := agentpolicy.ProbeUsableModel(ctx, agentpolicy.On(s.agentPolicy, tx), user, sp.WorkspaceID, b.Provider, b.ModelID)
	if errors.Is(err, agentpolicy.ErrModelUnusable) {
		return invalidAs(apierr.CodeModelUnknown, nil, "that model isn't available to you")
	}
	if denied, ok := agentpolicy.AsDenied(err); ok {
		*refused = denied.Reason
		return denied.API()
	}
	return err
}

func (s *Service) agentConsent(ctx context.Context, sp access.Space, a Actor, appID int64) (AppAgentConsent, error) {
	if err := may(sp, access.Read); err != nil {
		return AppAgentConsent{}, err
	}
	if _, err := s.appAccess(ctx, a, sp.ID, appID); err != nil {
		return AppAgentConsent{}, err
	}
	return readAgentConsent(ctx, s.db, appID, a.UserID)
}

func readAgentConsent(ctx context.Context, q queryer, appID, userID int64) (AppAgentConsent, error) {
	var out AppAgentConsent
	var at string
	err := q.QueryRowContext(ctx, `SELECT provider, model_id, granted_at FROM app_agent_consents WHERE app_id = ? AND user_id = ?`,
		appID, userID).Scan(&out.Provider, &out.ModelID, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return AppAgentConsent{}, nil
	}
	if err != nil {
		return AppAgentConsent{}, err
	}
	out.Granted, out.GrantedAt = true, &at
	return out, nil
}

func (s *Service) grantAgentConsent(ctx context.Context, sp access.Space, a Actor, appID int64, b agentConsentBody) (AppAgentConsent, error) {
	var out AppAgentConsent
	var refused agentpolicy.Reason
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := s.appAccessTx(ctx, tx, a, sp.ID, appID); err != nil {
			return err
		}
		if err := s.recheck(ctx, tx, a, sp.ID); err != nil {
			return err
		}
		if err := s.checkConsentModel(ctx, tx, sp, a.UserID, b, &refused); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO app_agent_consents (app_id, user_id, provider, model_id, granted_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (app_id, user_id) DO UPDATE SET provider = excluded.provider, model_id = excluded.model_id, granted_at = excluded.granted_at`,
			appID, a.UserID, b.Provider, b.ModelID, now()); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: sp.WorkspaceID, Actor: a.UserID, Action: audit.AppAgentConsentGranted,
			TargetType: audit.TargetUser, Target: a.UserID, Details: audit.Details{"app_id": appID}}); err != nil {
			return err
		}
		var err error
		out, err = readAgentConsent(ctx, tx, appID, a.UserID)
		return err
	})
	if refused != "" {
		agentpolicy.Refused(ctx, s.agentPolicy, sp.WorkspaceID, a.UserID, refused)
	}
	return out, err
}

func (s *Service) revokeAgentConsent(ctx context.Context, sp access.Space, a Actor, appID int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := may(sp, access.Read); err != nil {
			return err
		}
		if _, err := s.appAccessTx(ctx, tx, a, sp.ID, appID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM app_agent_consents WHERE app_id = ? AND user_id = ?`, appID, a.UserID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: sp.WorkspaceID, Actor: a.UserID, Action: audit.AppAgentConsentRevoked,
			TargetType: audit.TargetUser, Target: a.UserID, Details: audit.Details{"app_id": appID}})
	})
}

func (s *Service) handleAgentConsent(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	out, err := s.agentConsent(r.Context(), req.space, req.actor, req.app)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleGrantAgentConsent(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	if _, err := s.appAccess(r.Context(), req.actor, req.space.ID, req.app); err != nil {
		fail(w, r, err)
		return
	}
	var body agentConsentBody
	if !readJSON(w, r, &body) {
		return
	}
	out, err := s.grantAgentConsent(r.Context(), req.space, req.actor, req.app, body)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleRevokeAgentConsent(w http.ResponseWriter, r *http.Request) {
	req, ok := parse(w, r, true)
	if !ok {
		return
	}
	if err := s.revokeAgentConsent(r.Context(), req.space, req.actor, req.app); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
