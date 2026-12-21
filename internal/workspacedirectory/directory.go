package workspacedirectory

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

type PendingDeletion struct {
	State          string  `json:"state"`
	PurgeAfter     string  `json:"purge_after"`
	PurgeBlocked   *string `json:"purge_blocked"`
	PurgeCheckedAt *string `json:"purge_checked_at"`
}

type Entry struct {
	ID           int64            `json:"id"`
	Name         string           `json:"name"`
	CreatedAt    string           `json:"created_at"`
	IsSetup      bool             `json:"is_setup"`
	Members      int              `json:"members"`
	SharedSpaces int              `json:"shared_spaces"`
	Deletion     *PendingDeletion `json:"deletion"`
}

type Directory struct {
	Workspaces []Entry `json:"workspaces" apitypes:"nonnull"`
}

type Service struct {
	db *sql.DB
}

func New(db *sql.DB) *Service {
	return &Service{db: db}
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/workspace-directory", accounts.RequireOperator(http.HandlerFunc(s.handle)))
}

func (s *Service) List(ctx context.Context) (Directory, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.id, w.name, w.created_at, w.is_setup,
		(SELECT count(*) FROM memberships m WHERE m.workspace_id = w.id),
		(SELECT count(*) FROM spaces sp WHERE sp.workspace_id = w.id AND sp.kind = 'shared'),
		d.state, d.purge_after, d.purge_blocked, d.purge_checked_at
		FROM workspaces w
		LEFT JOIN workspace_deletions d ON d.workspace_id = w.id AND d.workspace_created_at = w.created_at
			AND d.state IN ('requested', 'purging')
		ORDER BY w.id`)
	if err != nil {
		return Directory{}, err
	}
	defer func() { _ = rows.Close() }()
	out := Directory{Workspaces: []Entry{}}
	for rows.Next() {
		var e Entry
		var state, purgeAfter, blocked, checked sql.NullString
		if err := rows.Scan(&e.ID, &e.Name, &e.CreatedAt, &e.IsSetup, &e.Members, &e.SharedSpaces, &state, &purgeAfter, &blocked, &checked); err != nil {
			return Directory{}, err
		}
		if state.Valid {
			e.Deletion = &PendingDeletion{State: state.String, PurgeAfter: purgeAfter.String}
			if blocked.Valid {
				e.Deletion.PurgeBlocked = &blocked.String
			}
			if checked.Valid {
				e.Deletion.PurgeCheckedAt = &checked.String
			}
		}
		out.Workspaces = append(out.Workspaces, e)
	}
	return out, rows.Err()
}

func (s *Service) handle(w http.ResponseWriter, r *http.Request) {
	list, err := s.List(r.Context())
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		slog.Error("workspacedirectory: list", "err", err)
		apierr.Internal(w)
		return
	}
	body, err := json.Marshal(list)
	if err != nil {
		slog.Error("workspacedirectory: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(append(body, '\n'))
}
