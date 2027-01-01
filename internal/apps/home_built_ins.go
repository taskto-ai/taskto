package apps

import (
	"context"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) homeBuiltIns(ctx context.Context, user, workspace int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind FROM home_built_ins WHERE workspace_id = ? AND user_id = ? ORDER BY kind`, workspace, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	kinds := []string{}
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			return nil, err
		}
		kinds = append(kinds, kind)
	}
	return kinds, rows.Err()
}

func (s *Service) handleHomeBuiltIn(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	switch kind {
	case "conversations", "knowledge", "boards", "resume", "files":
	default:
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, ErrNotFound.Error())
		return
	}
	user, workspace := homeCaller(r)
	query := `DELETE FROM home_built_ins WHERE workspace_id = ? AND user_id = ? AND kind = ?`
	if r.Method == http.MethodPut {
		query = `INSERT INTO home_built_ins (workspace_id, user_id, kind) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`
	}
	if _, err := s.db.ExecContext(r.Context(), query, workspace, user, kind); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
