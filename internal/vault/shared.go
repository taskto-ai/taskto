package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/integrations"
)

type SharedEntry struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Version   int64   `json:"version"`
	Source    string  `json:"source"`
	Answers   bool    `json:"answers"`
	Connector bool    `json:"connector"`
	Users     []int64 `json:"users" apitypes:"nonnull"`
}

type SharedList struct {
	Keys []SharedEntry `json:"keys" apitypes:"nonnull"`
}

type binding struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Tool     string `json:"tool"`
	Header   string `json:"header"`
	Source   string `json:"source"`
}

func (b binding) associated(workspace int64) []byte {
	return fmt.Appendf(nil, "workspace-key:v1:%d:%q:%q:%q:%q:%q", workspace, b.Name, b.Endpoint, b.Tool, b.Header, b.Source)
}

var toolPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

func (b binding) valid() bool {
	if !validLabel(b.Name) || len(b.Name) > 40 {
		return false
	}
	if b.Endpoint == "" {
		return b.Tool == "" && b.Header == ""
	}
	u, err := url.Parse(b.Endpoint)
	return err == nil && len(b.Endpoint) <= 512 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(b.Endpoint, "?#\\") && (u.Port() == "" || u.Port() == "443") && toolPattern.MatchString(b.Tool) && (b.Header == "bearer" || b.Header == "x-api-key")
}

func (s store) sharedRoutes(mux *http.ServeMux) {
	const base = "/api/workspaces/{workspace}/shared-keys"
	mux.Handle("GET "+base, s.accounts.RequireAdmin(http.HandlerFunc(s.sharedList)))
	mux.Handle("POST "+base, s.accounts.RequireAdmin(http.HandlerFunc(s.addShared)))
	mux.Handle("PUT "+base+"/{key}/answers", s.accounts.RequireAdmin(http.HandlerFunc(s.answers)))
	mux.Handle("PATCH "+base+"/{key}", s.accounts.RequireAdmin(http.HandlerFunc(s.changeShared)))
	mux.Handle("DELETE "+base+"/{key}", s.accounts.RequireAdmin(http.HandlerFunc(s.changeShared)))
}

func (s store) sharedList(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `
 SELECT k.id,k.name,k.version,k.source,k.endpoint<>'',k.answer_pin IS NOT NULL,g.user_id
 FROM workspace_keys k LEFT JOIN workspace_key_users g ON g.key_id=k.id AND g.workspace_id=k.workspace_id
 JOIN memberships m ON m.workspace_id=k.workspace_id AND m.user_id=? AND m.role='admin'
 JOIN users u ON u.id=m.user_id AND u.disabled_at IS NULL
 WHERE k.workspace_id=? ORDER BY k.name,g.user_id`, u.ID, m.WorkspaceID)
	if err != nil {
		apierr.Internal(w)
		return
	}
	defer rows.Close()
	list := SharedList{Keys: []SharedEntry{}}
	for rows.Next() {
		var e SharedEntry
		var id sql.NullInt64
		if err := rows.Scan(&e.ID, &e.Name, &e.Version, &e.Source, &e.Connector, &e.Answers, &id); err != nil {
			apierr.Internal(w)
			return
		}
		n := len(list.Keys)
		if n == 0 || list.Keys[n-1].ID != e.ID {
			e.Users = []int64{}
			list.Keys = append(list.Keys, e)
			n++
		}
		if id.Valid {
			list.Keys[n-1].Users = append(list.Keys[n-1].Users, id.Int64)
		}
	}
	if rows.Err() != nil {
		apierr.Internal(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}

func admin(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
	role, ok, err := auth.MemberRole(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	if !ok || role != auth.RoleAdmin {
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "admin required")
	}
	return nil
}

func changed() error {
	return apierr.New(http.StatusConflict, apierr.CodeSharedKeyChanged, "check the key and refresh")
}

func grantees(ctx context.Context, tx *sql.Tx, workspace, id int64) (map[int64]bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT user_id FROM workspace_key_users WHERE workspace_id=? AND key_id=?", workspace, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	kept := map[int64]bool{}
	for rows.Next() {
		var user int64
		if err := rows.Scan(&user); err != nil {
			return nil, err
		}
		kept[user] = true
	}
	return kept, rows.Err()
}

func members(ctx context.Context, tx *sql.Tx, workspace, id int64, users []int64, kept map[int64]bool, action string) error {
	if len(users) > 100 {
		return changed()
	}
	for _, user := range users {
		_, ok, err := auth.MemberRole(ctx, tx, workspace, user)
		if err != nil {
			return err
		}
		if !ok && !kept[user] {
			return changed()
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO workspace_key_users (workspace_id,key_id,user_id) VALUES (?,?,?) ON CONFLICT DO NOTHING`, workspace, id, user)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return changed()
		}
	}
	return audit.Record(ctx, tx, audit.Event{Action: action, Workspace: workspace, TargetType: audit.TargetWorkspace, Target: workspace, Details: audit.Details{"entry": id, "members": len(users)}})
}

func (s store) addShared(w http.ResponseWriter, r *http.Request) {
	var req struct {
		binding
		Users     []int64             `json:"users"`
		Value     integrations.Secret `json:"value"`
		Reference integrations.Secret `json:"reference"`
	}
	if !apierr.ReadJSON(w, r, &req, 100<<10) {
		return
	}
	raw := req.Value.Reveal()
	if !req.valid() || invalidKey(req.Name, req.Value) || strings.Contains(req.Endpoint, strings.TrimSpace(raw)) || strings.Contains(req.Tool, strings.TrimSpace(raw)) || (req.Endpoint != "" && !headerValue(raw)) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid key or connector")
		return
	}
	if s.key == nil {
		apierr.Internal(w)
		return
	}
	switch req.Source {
	case "local":
		if req.Reference != "" || accountPattern.MatchString(raw) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid local key")
			return
		}
	case "onepassword":
		if req.Endpoint == "" || !validReference(raw, req.Reference.Reveal()) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "invalid provider reference")
			return
		}
		if !s.write(w, r, admin) {
			return
		}
		probe := resolve(r.Context(), s.read, req.Value, req.Reference)
		if probe == "" || strings.Contains(req.Name, probe.Reveal()) || strings.Contains(req.Endpoint, probe.Reveal()) || strings.Contains(req.Tool, probe.Reveal()) {
			apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeVaultProviderUnavailable, "provider unavailable")
			return
		}
		raw += "\x00" + req.Reference.Reveal()
	default:
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "unknown source")
		return
	}
	ok := s.write(w, r, func(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
		if err := admin(ctx, tx, workspace, user); err != nil {
			return err
		}
		sealed, err := s.key.Seal([]byte(raw), req.associated(workspace))
		if err != nil {
			return err
		}
		var id int64
		err = tx.QueryRowContext(ctx, `INSERT INTO workspace_keys (workspace_id,name,endpoint,tool,header,source,sealed)
 SELECT ?,?,?,?,?,?,? WHERE (SELECT count(*) FROM workspace_keys WHERE workspace_id=?)<100
 ON CONFLICT DO NOTHING RETURNING id`, workspace, req.Name, req.Endpoint, req.Tool, req.Header, req.Source, sealed, workspace).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return changed()
		}
		if err != nil {
			return err
		}
		return members(ctx, tx, workspace, id, req.Users, nil, audit.SharedKeyAdded)
	})
	if ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

func headerValue(raw string) bool {
	return raw != "" && len(raw) <= 16<<10 && strings.IndexFunc(raw, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

func (s store) changeShared(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("key"), 10, 64)
	var req struct {
		Users   []int64 `json:"users"`
		Version int64   `json:"version"`
	}
	if r.Method == http.MethodPatch && !apierr.ReadJSON(w, r, &req, 4096) {
		return
	}
	ok := s.write(w, r, func(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
		if err := admin(ctx, tx, workspace, user); err != nil {
			return err
		}
		if r.Method == http.MethodDelete {
			res, err := tx.ExecContext(ctx, "DELETE FROM workspace_keys WHERE workspace_id=? AND id=?", workspace, id)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				return changed()
			}
			return members(ctx, tx, workspace, id, nil, nil, audit.SharedKeyRemoved)
		}
		res, err := tx.ExecContext(ctx, "UPDATE workspace_keys SET version=version+1 WHERE workspace_id=? AND id=? AND version=?", workspace, id, req.Version)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return changed()
		}
		kept, err := grantees(ctx, tx, workspace, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM workspace_key_users WHERE workspace_id=? AND key_id=?", workspace, id); err != nil {
			return err
		}
		return members(ctx, tx, workspace, id, req.Users, kept, audit.SharedKeyChanged)
	})
	if ok {
		w.WriteHeader(http.StatusNoContent)
	}
}
