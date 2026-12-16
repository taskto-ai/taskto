package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/serverkey"
)

type Saved struct {
	Name string `json:"name"`
}

type Entry struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type List struct {
	Keys []Entry `json:"keys" apitypes:"nonnull"`
}

type store struct {
	db       *sql.DB
	accounts *auth.Service
	key      *serverkey.Key
	read     resolver
}

func Routes(mux *http.ServeMux, accounts *auth.Service, db *sql.DB, key *serverkey.Key, connectors *Connectors) {
	const base = "/api/me/workspaces/{workspace}/keys"
	s := store{db: db, accounts: accounts, key: key}
	if connectors != nil {
		s.read = connectors.read
	}
	s.sharedRoutes(mux)
	mux.Handle("GET "+base, accounts.RequireMember(http.HandlerFunc(s.list)))
	mux.Handle("POST "+base, accounts.RequireMember(http.HandlerFunc(s.create)))
	mux.Handle("DELETE "+base+"/{key}", accounts.RequireMember(http.HandlerFunc(s.remove)))
}

func (s store) list(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	rows, err := s.db.QueryContext(r.Context(), "SELECT id, name FROM personal_keys WHERE workspace_id = ? AND user_id = ? ORDER BY name", m.WorkspaceID, u.ID)
	if err != nil {
		apierr.Internal(w)
		return
	}
	defer rows.Close()
	list := List{Keys: []Entry{}}
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(&entry.ID, &entry.Name); err != nil {
			apierr.Internal(w)
			return
		}
		list.Keys = append(list.Keys, entry)
	}
	if rows.Err() != nil {
		apierr.Internal(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

func (s store) write(w http.ResponseWriter, r *http.Request, change func(context.Context, *sql.Tx, int64, int64) error) bool {
	m, _ := auth.MembershipFrom(r.Context())
	ok, err := s.accounts.InSession(w, r, func(ctx context.Context, tx *sql.Tx, user int64) error {
		_, member, err := auth.MemberRole(ctx, tx, m.WorkspaceID, user)
		if err != nil {
			return err
		}
		if !member {
			return apierr.New(http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
		}
		return change(ctx, tx, m.WorkspaceID, user)
	})
	var refusal *apierr.Error
	switch {
	case errors.As(err, &refusal):
		apierr.WriteError(w, refusal)
	case err != nil:
		apierr.Internal(w)
	}
	return ok
}

var (
	labelPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
	keyPattern   = regexp.MustCompile(`(?i)(?:^|_)(?:sk_|rk_(?:live|test)_|gh[pousr]_|github_pat_|ttp_|AIza|AKIA|ASIA|npm_|hf_|ops_|op_service_account_)[a-z0-9_]{12,}|^[a-f0-9]{32,}$`)
)

func validLabel(name string) bool {
	if !labelPattern.MatchString(name) || keyPattern.MatchString(name) {
		return false
	}
	return len(name) < 32 || !strings.ContainsAny(name, "0123456789") || name == strings.ToUpper(name) || name == strings.ToLower(name)
}

func (s store) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string              `json:"name"`
		Value integrations.Secret `json:"value"`
	}
	if !apierr.ReadJSON(w, r, &req, 100<<10) {
		return
	}
	if invalidKey(req.Name, req.Value) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid key name or value")
		return
	}
	if s.key == nil {
		apierr.Internal(w)
		return
	}
	ok := s.write(w, r, func(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
		return s.save(ctx, tx, workspace, user, req.Name, req.Value)
	})
	if ok {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(Saved{Name: req.Name})
	}
}

func (s store) remove(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("key"), 10, 64)
	ok := s.write(w, r, func(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
		var found int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM personal_keys WHERE workspace_id = ? AND user_id = ? AND id = ?", workspace, user, id).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.PersonalKeyDeleted,
			TargetType: audit.TargetPersonalKey, Target: found}); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM personal_keys WHERE workspace_id = ? AND user_id = ? AND id = ?", workspace, user, found)
		return err
	})
	if ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s store) save(ctx context.Context, tx *sql.Tx, workspace, user int64, name string, value integrations.Secret) error {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM personal_keys WHERE workspace_id = ? AND user_id = ?", workspace, user).Scan(&count); err != nil {
		return err
	}
	if count >= 100 {
		return apierr.New(http.StatusConflict, apierr.CodeVaultLimit, "personal key limit reached")
	}
	ad := fmt.Appendf(nil, "personal-key:v1:%d:%d:%s", workspace, user, name)
	sealed, err := s.key.Seal([]byte(value.Reveal()), ad)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
			INSERT INTO personal_keys (workspace_id, user_id, name, sealed) VALUES (?, ?, ?, ?)
			ON CONFLICT(workspace_id, user_id, name) DO NOTHING`, workspace, user, name, sealed)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return apierr.New(http.StatusConflict, apierr.CodeVaultNameTaken, "personal key name already in use")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.PersonalKeySaved,
		TargetType: audit.TargetPersonalKey, Target: id})
}

func invalidKey(name string, value integrations.Secret) bool {
	trimmed := strings.TrimSpace(value.Reveal())
	return !validLabel(name) || trimmed == "" || len(value) > 16<<10 || strings.Contains(name, trimmed)
}
