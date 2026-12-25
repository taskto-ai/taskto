package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

type Standing struct {
	Member    bool
	Admin     bool
	Operator  bool
	OrgAdmin  bool
	Computers bool
}

func (s *Service) Standing(ctx context.Context, workspaceID, userID int64) (Standing, error) {
	out := Standing{Computers: s.opts.Computers}
	role, member, err := MemberRole(ctx, s.db, workspaceID, userID)
	if err != nil || !member {
		return out, err
	}
	out.Member, out.Admin = true, role == RoleAdmin
	if out.Operator, err = isOperator(ctx, s.db, userID); err != nil {
		return out, err
	}
	_, out.OrgAdmin, err = organizationOfAdmin(ctx, s.db, userID)
	return out, err
}

type OwnSettings struct {
	Locale   string `json:"locale"`
	TimeZone string `json:"time_zone"`
}

type OwnSettingsChange struct {
	Locale   *string
	TimeZone *string
}

func (s *Service) OwnSettings(ctx context.Context, userID int64) (OwnSettings, error) {
	var out OwnSettings
	err := s.db.QueryRowContext(ctx, `SELECT locale, time_zone FROM users WHERE id = ?`, userID).Scan(&out.Locale, &out.TimeZone)
	return out, err
}

func (s *Service) ChangeOwnSettings(ctx context.Context, userID int64, c OwnSettingsChange) (OwnSettings, error) {
	if c.Locale != nil && !ValidLocale(*c.Locale) {
		return OwnSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeLocaleInvalid, errBadLocale)
	}
	if c.TimeZone != nil && !ValidTimeZone(*c.TimeZone) {
		return OwnSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeTimeZoneInvalid, errBadTimeZone)
	}
	ctx = audit.WithActor(ctx, userID)
	if c.TimeZone != nil {
		if err := s.setTimeZone(ctx, userID, *c.TimeZone, false); err != nil {
			return OwnSettings{}, settingsRefusal(err)
		}
	}
	if c.Locale != nil {
		err := s.write(ctx, func(tx *sql.Tx) error {
			if err := EnsureActorEnabled(ctx, tx); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE users SET locale = ? WHERE id = ?`, *c.Locale, userID)
			return err
		})
		if err != nil {
			return OwnSettings{}, settingsRefusal(err)
		}
	}
	return s.OwnSettings(ctx, userID)
}

type WorkspaceSettings struct {
	Name        string `json:"name"`
	Locale      string `json:"locale"`
	PublicLinks string `json:"public_links"`
}

type WorkspaceSettingsChange struct {
	Name        *string
	Locale      *string
	PublicLinks *string
}

func (s *Service) WorkspaceSettings(ctx context.Context, workspaceID int64) (WorkspaceSettings, error) {
	var out WorkspaceSettings
	err := s.db.QueryRowContext(ctx, `SELECT name, locale, public_links FROM workspaces WHERE id = ?`, workspaceID).
		Scan(&out.Name, &out.Locale, &out.PublicLinks)
	return out, err
}

func (s *Service) ChangeWorkspaceSettings(ctx context.Context, workspaceID, userID int64, c WorkspaceSettingsChange) (WorkspaceSettings, error) {
	change := workspaceChange{locale: c.Locale, publicLinks: c.PublicLinks}
	if c.Name != nil {
		name := strings.TrimSpace(*c.Name)
		if !validName(name) {
			return WorkspaceSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeWorkspaceNameLength, "invalid workspace name", apierr.Params{"max": maxNameLen})
		}
		change.name = &name
	}
	if c.Locale != nil && !ValidLocale(*c.Locale) {
		return WorkspaceSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeLocaleInvalid, errBadLocale)
	}
	if c.PublicLinks != nil && *c.PublicLinks != "on" && *c.PublicLinks != "off" {
		return WorkspaceSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, `public_links is "on" or "off"`)
	}
	ctx = audit.WithActor(ctx, userID)
	if !change.empty() {
		if _, _, err := s.changeWorkspace(ctx, workspaceID, userID, change); err != nil {
			return WorkspaceSettings{}, settingsRefusal(err)
		}
	}
	return s.WorkspaceSettings(ctx, workspaceID)
}

func settingsRefusal(err error) error {
	switch {
	case errors.Is(err, errAccountDisabled):
		return apierr.New(http.StatusForbidden, apierr.CodeAccountDisabled, errAccountDisabled.Error())
	case errors.Is(err, errNotAdmin):
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	return err
}
