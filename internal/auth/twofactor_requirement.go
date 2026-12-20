package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

var (
	errEnrolmentRequired = errors.New("this workspace requires two-factor sign-in: turn it on in Settings → Password and two-factor sign-in, then try again")
	errRequirementSelf   = errors.New("turn on your own two-factor sign-in first: with the requirement on, you would be locked out of this workspace")
)

func (s *Service) routesTwoFactorRequirement(mux *http.ServeMux) {
	mux.Handle("PUT /api/workspaces/{workspace}/two-factor-requirement",
		refuseTokens(s.RequireAdmin(http.HandlerFunc(s.handleSetTwoFactorRequirement)).ServeHTTP))
}

func (s *Service) unenrolledPasswordUser(ctx context.Context, q querier, userID int64) (bool, error) {
	if s.opts.DisablePasswordLogin {
		return false, nil
	}
	var enrolled, hasPassword bool
	err := q.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = ?1 AND enabled_at IS NOT NULL),
		       COALESCE((SELECT password_hash != '' FROM users WHERE id = ?1), 0)`, userID).Scan(&enrolled, &hasPassword)
	return hasPassword && !enrolled, err
}

func (s *Service) gatedUser(ctx context.Context, q querier, userID int64, session string) (bool, error) {
	if unenrolled, err := s.unenrolledPasswordUser(ctx, q, userID); err != nil || !unenrolled {
		return false, err
	}
	if session == "" {
		return true, nil
	}
	in, err := s.sessionSignIn(ctx, q, userID, session, s.now())
	if errors.Is(err, errSessionGone) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return in.Method != loginSSO, nil
}

func (s *Service) gatedRequest(r *http.Request, m Membership, userID int64, viaToken bool) (bool, error) {
	if !m.RequireTwoFactor {
		return false, nil
	}
	session := ""
	if !viaToken {
		session = s.sessionToken(r)
	}
	return s.gatedUser(r.Context(), s.db, userID, session)
}

func (s *Service) TokenGated(ctx context.Context, workspaceID, userID int64) (bool, error) {
	var required bool
	if err := s.db.QueryRowContext(ctx, `SELECT require_two_factor FROM workspaces WHERE id = ?`, workspaceID).Scan(&required); err != nil {
		return false, err
	}
	if !required {
		return false, nil
	}
	return s.gatedUser(ctx, s.db, userID, "")
}

func (s *Service) markEnrolmentRequired(ctx context.Context, r *http.Request, userID int64, ws []Membership) error {
	required := false
	for _, m := range ws {
		required = required || m.RequireTwoFactor
	}
	if !required {
		return nil
	}
	session := ""
	if _, isBearer := BearerToken(r); !isBearer {
		session = s.sessionToken(r)
	}
	gated, err := s.gatedUser(ctx, s.db, userID, session)
	if err != nil {
		return err
	}
	for i := range ws {
		ws[i].EnrolmentRequired = gated && ws[i].RequireTwoFactor
	}
	return nil
}

func writeEnrolmentRequired(w http.ResponseWriter) {
	apierr.Write(w, http.StatusForbidden, apierr.CodeTwoFactorEnrolmentRequired, errEnrolmentRequired.Error())
}

func (s *Service) handleSetTwoFactorRequirement(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	m, _ := MembershipFrom(r.Context())
	var req struct {
		Required *bool `json:"required"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Required == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "required is true or false")
		return
	}
	err := s.write(r.Context(), func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(r.Context(), tx); err != nil {
			return err
		}
		if role, member, err := MemberRole(r.Context(), tx, m.WorkspaceID, u.ID); err != nil {
			return err
		} else if !member || role != RoleAdmin {
			return errNotAdmin
		}
		var current bool
		if err := tx.QueryRowContext(r.Context(), `SELECT require_two_factor FROM workspaces WHERE id = ?`, m.WorkspaceID).Scan(&current); err != nil {
			return err
		}
		if current == *req.Required {
			return nil
		}
		if *req.Required {
			if unenrolled, err := s.unenrolledPasswordUser(r.Context(), tx, u.ID); err != nil {
				return err
			} else if unenrolled {
				return errRequirementSelf
			}
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE workspaces SET require_two_factor = ? WHERE id = ?`, *req.Required, m.WorkspaceID); err != nil {
			return err
		}
		return audit.Record(r.Context(), tx, audit.Event{Workspace: m.WorkspaceID, Action: audit.TwoFactorRequirementChanged,
			TargetType: audit.TargetWorkspace, Target: m.WorkspaceID, Details: audit.Details{"required": *req.Required}})
	})
	switch {
	case errors.Is(err, errAccountDisabled):
		accountDisabled(w)
		return
	case errors.Is(err, errNotAdmin):
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
		return
	case errors.Is(err, errRequirementSelf):
		apierr.Write(w, http.StatusConflict, apierr.CodeTwoFactorRequirementSelf, err.Error())
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	m.RequireTwoFactor = *req.Required
	writeJSON(w, http.StatusOK, m)
}
