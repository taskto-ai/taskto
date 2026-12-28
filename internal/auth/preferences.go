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
	Also     func(ctx context.Context, tx *sql.Tx) error
}

func ownSettingsIn(ctx context.Context, q rowReader, userID int64) (OwnSettings, error) {
	var out OwnSettings
	err := q.QueryRowContext(ctx, `SELECT locale, time_zone FROM users WHERE id = ?`, userID).Scan(&out.Locale, &out.TimeZone)
	return out, err
}

func (s *Service) OwnSettings(ctx context.Context, userID int64) (OwnSettings, error) {
	return ownSettingsIn(ctx, s.db, userID)
}

func (s *Service) ChangeOwnSettings(ctx context.Context, userID int64, c OwnSettingsChange) (OwnSettings, error) {
	if c.Locale != nil && !ValidLocale(*c.Locale) {
		return OwnSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeLocaleInvalid, errBadLocale)
	}
	if c.TimeZone != nil && !ValidTimeZone(*c.TimeZone) {
		return OwnSettings{}, apierr.New(http.StatusBadRequest, apierr.CodeTimeZoneInvalid, errBadTimeZone)
	}
	ctx = audit.WithActor(ctx, userID)
	var out OwnSettings
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		if c.TimeZone != nil {
			if err := s.setTimeZoneTx(ctx, tx, userID, *c.TimeZone, false); err != nil {
				return err
			}
		}
		if c.Locale != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET locale = ? WHERE id = ?`, *c.Locale, userID); err != nil {
				return err
			}
		}
		if c.Also != nil {
			if err := c.Also(ctx, tx); err != nil {
				return err
			}
		}
		var err error
		out, err = ownSettingsIn(ctx, tx, userID)
		return err
	})
	if err != nil {
		return OwnSettings{}, settingsRefusal(err)
	}
	return out, nil
}

type WorkspaceSettings struct {
	Name        string `json:"name"`
	Locale      string `json:"locale"`
	PublicLinks string `json:"public_links"`
}

type WorkspaceSettingsChange struct {
	Name        *string
	CurrentName *string
	Locale      *string
	PublicLinks *string
	Also        func(ctx context.Context, tx *sql.Tx) error
}

type rowReader interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func WorkspaceSettingsIn(ctx context.Context, q rowReader, workspaceID int64) (WorkspaceSettings, error) {
	var out WorkspaceSettings
	err := q.QueryRowContext(ctx, `SELECT name, locale, public_links FROM workspaces WHERE id = ?`, workspaceID).
		Scan(&out.Name, &out.Locale, &out.PublicLinks)
	return out, err
}

func (s *Service) WorkspaceSettings(ctx context.Context, workspaceID int64) (WorkspaceSettings, error) {
	return WorkspaceSettingsIn(ctx, s.db, workspaceID)
}

func (s *Service) ChangeWorkspaceSettings(ctx context.Context, workspaceID, userID int64, c WorkspaceSettingsChange) error {
	change := workspaceChange{locale: c.Locale, publicLinks: c.PublicLinks, also: c.Also}
	if c.Name != nil {
		name := strings.TrimSpace(*c.Name)
		if !validName(name) {
			return apierr.New(http.StatusBadRequest, apierr.CodeWorkspaceNameLength, "invalid workspace name", apierr.Params{"max": maxNameLen})
		}
		if c.CurrentName == nil {
			return apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "current_name is required with name")
		}
		change.name, change.currentName = &name, c.CurrentName
	} else if c.CurrentName != nil {
		return apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "name is required with current_name")
	}
	if c.Locale != nil && !ValidLocale(*c.Locale) {
		return apierr.New(http.StatusBadRequest, apierr.CodeLocaleInvalid, errBadLocale)
	}
	if c.PublicLinks != nil && *c.PublicLinks != "on" && *c.PublicLinks != "off" {
		return apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, `public_links is "on" or "off"`)
	}
	if change.empty() && change.also == nil {
		return nil
	}
	_, currentName, err := s.changeWorkspace(audit.WithActor(ctx, userID), workspaceID, userID, change)
	if errors.Is(err, errWorkspaceNameChanged) {
		return apierr.New(http.StatusConflict, apierr.CodeWorkspaceNameChanged,
			"the workspace was renamed meanwhile and nothing was changed: tell the person its name now and ask again", apierr.Params{"current": currentName})
	}
	return settingsRefusal(err)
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
