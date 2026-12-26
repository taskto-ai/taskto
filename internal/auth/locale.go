package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

var localeRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z][a-z]{3})?(-([A-Z]{2}|[0-9]{3}))?$`)

func ValidLocale(tag string) bool {
	return tag == "" || localeRe.MatchString(tag)
}

const errBadLocale = `locale must be a BCP 47 tag such as "pt-BR", or "" for none`

type MeUser struct {
	User
	Picture  string `json:"picture,omitempty"`
	Locale   string `json:"locale"`
	TimeZone string `json:"time_zone"`
}

func (s *Service) UserLocale(ctx context.Context, userID int64) (string, error) {
	var locale string
	err := s.db.QueryRowContext(ctx, `SELECT locale FROM users WHERE id = ?`, userID).Scan(&locale)
	return locale, err
}

func (s *Service) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	var req struct {
		Name            *string `json:"name"`
		Locale          *string `json:"locale"`
		TimeZone        *string `json:"time_zone"`
		BrowserTimeZone *string `json:"browser_time_zone"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var name string
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if !validName(name) {
			nameError(w)
			return
		}
	}
	if req.Locale != nil && !ValidLocale(*req.Locale) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeLocaleInvalid, errBadLocale)
		return
	}
	if !s.updateTimeZone(w, r, u.ID, req.TimeZone, req.BrowserTimeZone) {
		return
	}
	if req.Name != nil {
		if err := s.setName(r.Context(), u.ID, name); errors.Is(err, errAccountDisabled) {
			accountDisabled(w)
			return
		} else if err != nil {
			serverError(w, r, err)
			return
		}
		u.Name = name
	}
	if req.Locale != nil {
		if _, err := s.db.ExecContext(r.Context(), `UPDATE users SET locale = ? WHERE id = ?`, *req.Locale, u.ID); err != nil {
			serverError(w, r, err)
			return
		}
	}
	s.writeMe(w, r, http.StatusOK, u)
}

func (s *Service) setName(ctx context.Context, userID int64, name string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ?`, name, userID)
		return err
	})
}

const (
	MinPublicFormDailyCap = 1
	MaxPublicFormDailyCap = 10000
)

func parseDailyCap(raw json.RawMessage) (value int, set, ok bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0, false, true
	}
	value, err := strconv.Atoi(text)
	if err != nil || value < MinPublicFormDailyCap || value > MaxPublicFormDailyCap {
		return 0, true, false
	}
	return value, true, true
}

var errNotAdmin = errors.New("auth: the caller is no longer an admin of the workspace")

var errWorkspaceNameChanged = errors.New("auth: the workspace's name changed")

type workspaceChange struct {
	name        *string
	currentName *string
	locale      *string
	publicLinks *string
	nodes       *string
	dailyCap    *int
	also        func(ctx context.Context, tx *sql.Tx) error
}

func (c workspaceChange) empty() bool {
	return c.name == nil && c.locale == nil && c.publicLinks == nil && c.nodes == nil && c.dailyCap == nil
}

func (s *Service) changeWorkspace(ctx context.Context, workspaceID, userID int64, c workspaceChange) (ended []int64, currentName string, err error) {
	err = s.write(ctx, func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		if role, member, err := MemberRole(ctx, tx, workspaceID, userID); err != nil {
			return err
		} else if !member || role != RoleAdmin {
			return errNotAdmin
		}
		if c.name != nil && c.currentName != nil {
			if err := tx.QueryRowContext(ctx, `SELECT name FROM workspaces WHERE id = ?`, workspaceID).Scan(&currentName); err != nil {
				return err
			}
			if currentName != *c.currentName {
				return errWorkspaceNameChanged
			}
		}
		if c.nodes != nil && *c.nodes == nodesOff {
			var err error
			if ended, err = dropNodes(ctx, tx, workspaceID, userID); err != nil {
				return err
			}
		}
		if !c.empty() {
			if err := recordWorkspaceChange(ctx, tx, workspaceID, c); err != nil {
				return err
			}
		}
		if c.also != nil {
			return c.also(ctx, tx)
		}
		return nil
	})
	return ended, currentName, err
}

func recordWorkspaceChange(ctx context.Context, tx *sql.Tx, workspaceID int64, c workspaceChange) error {
	if _, err := tx.ExecContext(ctx, `UPDATE workspaces SET name = COALESCE(?, name), locale = COALESCE(?, locale), public_links = COALESCE(?, public_links), nodes = COALESCE(?, nodes), public_form_daily_cap = COALESCE(?, public_form_daily_cap) WHERE id = ?`,
		c.name, c.locale, c.publicLinks, c.nodes, c.dailyCap, workspaceID); err != nil {
		return err
	}
	details := audit.Details{"fields": []string{}}
	if c.locale != nil {
		details = localeDetails(*c.locale)
	}
	if c.name != nil {
		details["fields"] = append(details["fields"].([]string), "name")
	}
	if c.publicLinks != nil {
		details["fields"] = append(details["fields"].([]string), "public_links")
		details["enabled"] = *c.publicLinks == "on"
	}
	if c.nodes != nil {
		details["fields"] = append(details["fields"].([]string), "nodes")
		details["allowed"] = *c.nodes == nodesAllowed
	}
	if c.dailyCap != nil {
		details["fields"] = append(details["fields"].([]string), "public_form_daily_cap")
		details["cap"] = *c.dailyCap
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.WorkspaceUpdated,
		TargetType: audit.TargetWorkspace, Target: workspaceID, Details: details})
}

func (s *Service) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	m, _ := MembershipFrom(r.Context())
	var req struct {
		Name               *string         `json:"name"`
		CurrentName        *string         `json:"current_name"`
		Locale             *string         `json:"locale"`
		PublicLinks        *string         `json:"public_links"`
		Nodes              json.RawMessage `json:"nodes"`
		PublicFormDailyCap json.RawMessage `json:"public_form_daily_cap"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var name string
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if !validName(name) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeWorkspaceNameLength, "invalid workspace name", apierr.Params{"max": maxNameLen})
			return
		}
		if req.CurrentName == nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "current_name is required")
			return
		}
	} else if req.CurrentName != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "name is required")
		return
	}
	dailyCap, capSet, capOK := parseDailyCap(req.PublicFormDailyCap)
	if !capOK {
		apierr.Write(w, http.StatusBadRequest, apierr.CodePublicFormCapInvalid, "the daily limit of a public form is a whole number in range",
			apierr.Params{"min": MinPublicFormDailyCap, "max": MaxPublicFormDailyCap})
		return
	}
	if req.Locale != nil && !ValidLocale(*req.Locale) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeLocaleInvalid, errBadLocale)
		return
	}
	if req.PublicLinks != nil && *req.PublicLinks != "on" && *req.PublicLinks != "off" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `public_links is "on" or "off"`)
		return
	}
	nodes, nodesOK := parseNodesSwitch(req.Nodes)
	if !nodesOK {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `nodes is "allowed" or "off"`)
		return
	}
	change := workspaceChange{locale: req.Locale, publicLinks: req.PublicLinks, nodes: nodes}
	if req.Name != nil {
		change.name, change.currentName = &name, req.CurrentName
	}
	if capSet {
		change.dailyCap = &dailyCap
	}
	if !change.empty() {
		ended, currentName, err := s.changeWorkspace(r.Context(), m.WorkspaceID, u.ID, change)
		if errors.Is(err, errWorkspaceNameChanged) {
			writeJSON(w, http.StatusConflict, WorkspaceNameChanged{Error: "workspace name changed", Code: string(apierr.CodeWorkspaceNameChanged), Current: currentName})
			return
		}
		if errors.Is(err, errAccountDisabled) {
			accountDisabled(w)
			return
		}
		if errors.Is(err, errNotAdmin) {
			apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		if req.Name != nil {
			m.WorkspaceName = name
		}
		s.nodesEnded(ended)
		if req.Locale != nil {
			m.Locale = *req.Locale
		}
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Service) Language(r *http.Request, browser string) string {
	u, _ := UserFrom(r.Context())
	picked, err := s.UserLocale(r.Context(), u.ID)
	if err != nil {
		slog.WarnContext(r.Context(), "auth: reading the user's language", "user", u.ID, "err", err)
	}
	if picked != "" {
		return picked
	}
	if browser != "" {
		return browser
	}
	m, _ := MembershipFrom(r.Context())
	return m.Locale
}

func localeDetails(locale string) audit.Details {
	d := audit.Details{"fields": []string{"locale"}}
	if locale != "" {
		d["locale"] = locale
	}
	return d
}

type WorkspaceNameChanged struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Current string `json:"current"`
}
