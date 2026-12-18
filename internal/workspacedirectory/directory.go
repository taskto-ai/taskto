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

type Entry struct {
	Name         string `json:"name"`
	CreatedAt    string `json:"created_at"`
	Members      int    `json:"members"`
	SharedSpaces int    `json:"shared_spaces"`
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
	rows, err := s.db.QueryContext(ctx, `SELECT w.name, w.created_at,
		(SELECT count(*) FROM memberships m WHERE m.workspace_id = w.id),
		(SELECT count(*) FROM spaces sp WHERE sp.workspace_id = w.id AND sp.kind = 'shared')
		FROM workspaces w ORDER BY w.id`)
	if err != nil {
		return Directory{}, err
	}
	defer func() { _ = rows.Close() }()
	out := Directory{Workspaces: []Entry{}}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Name, &e.CreatedAt, &e.Members, &e.SharedSpaces); err != nil {
			return Directory{}, err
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
