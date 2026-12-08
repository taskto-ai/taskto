package access

import (
	"database/sql"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/auth"
)

func (c *Checker) handleRequestAccess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SpaceID int64 `json:"space_id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	allowed, _ := c.requests.Take(fmt.Sprint(u.ID))
	if allowed {
		err := c.write(r.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `INSERT INTO space_access_requests (workspace_id, space_id, user_id)
                SELECT s.workspace_id, s.id, m.user_id FROM spaces s
                JOIN memberships m ON m.workspace_id = s.workspace_id AND m.user_id = ?
                JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL
                WHERE s.id = ? AND s.workspace_id = ? AND s.kind = 'shared' AND s.archived_at IS NULL
                  AND NOT EXISTS (SELECT 1 FROM space_members sm WHERE sm.space_id = s.id AND sm.user_id = m.user_id)
                ON CONFLICT DO NOTHING`, u.ID, req.SpaceID, m.WorkspaceID)
			return err
		})
		if err != nil {
			serverError(w, r, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

type SpaceAccessRequest struct {
	SpaceID   int64  `json:"space_id"`
	UserID    int64  `json:"user_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	CreatedAt string `json:"created_at"`
}

type SpaceAccessRequestList struct {
	Requests []SpaceAccessRequest `json:"requests" apitypes:"nonnull"`
}

func (c *Checker) handleRequests(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	rows, err := c.reads.QueryContext(r.Context(), `SELECT q.space_id, q.user_id, u.name, u.email, q.created_at
        FROM space_access_requests q JOIN users u ON u.id = q.user_id
        JOIN spaces s ON s.id = q.space_id AND s.workspace_id = q.workspace_id
        JOIN memberships m ON m.workspace_id = q.workspace_id AND m.user_id = q.user_id
        WHERE q.workspace_id = ? AND s.kind = 'shared' AND s.archived_at IS NULL AND u.disabled_at IS NULL
        ORDER BY q.created_at, q.user_id`, m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	requests := []SpaceAccessRequest{}
	for rows.Next() {
		var q SpaceAccessRequest
		if err := rows.Scan(&q.SpaceID, &q.UserID, &q.Name, &q.Email, &q.CreatedAt); err != nil {
			serverError(w, r, err)
			return
		}
		requests = append(requests, q)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, SpaceAccessRequestList{Requests: requests})
}

func (c *Checker) handleDismissRequest(w http.ResponseWriter, r *http.Request) {
	s, ok := c.sharedSpace(w, r)
	if !ok {
		return
	}
	id, ok := pathUser(w, r)
	if !ok {
		return
	}
	actor, _ := auth.UserFrom(r.Context())
	_, err := c.db.ExecContext(r.Context(), `DELETE FROM space_access_requests WHERE workspace_id = ? AND space_id = ? AND user_id = ?
		AND EXISTS (SELECT 1 FROM spaces WHERE id = ? AND workspace_id = ? AND generation = ?)
		AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = ? AND m.user_id = ? AND m.role = 'admin' AND u.disabled_at IS NULL)`,
		s.WorkspaceID, s.ID, id, s.ID, s.WorkspaceID, s.Generation, s.WorkspaceID, actor.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
