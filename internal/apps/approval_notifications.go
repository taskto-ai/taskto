package apps

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/notifications"
)

type ApprovalCount struct {
	Count int `json:"count"`
}

func notifyApproval(ctx context.Context, tx *sql.Tx, workspace, id int64, kind string) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT m.user_id FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND m.role = 'admin' AND u.disabled_at IS NULL`, workspace)
	if err != nil {
		return false, err
	}
	var users []int64
	for rows.Next() {
		var user int64
		if err := rows.Scan(&user); err != nil {
			rows.Close()
			return false, err
		}
		users = append(users, user)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, user := range users {
		if err := notifications.Add(ctx, tx, notifications.Notice{UserID: user, WorkspaceID: workspace, Kind: notifications.KindApprovalRequested, Ref: notifications.Ref{Approval: id, ApprovalType: kind}, DedupeKey: fmt.Sprintf("%s:%d", kind, id)}); err != nil {
			return false, err
		}
	}
	return len(users) > 0, nil
}

func (s *Service) handleApprovalCount(w http.ResponseWriter, r *http.Request) {
	workspace, user := approvalCaller(r)
	var out ApprovalCount
	err := s.snapshot(r.Context(), func(q queryer) error {
		if err := ensureDecider(r.Context(), q, workspace, user); err != nil {
			return err
		}
		return q.QueryRowContext(r.Context(), `SELECT
   (SELECT count(*) FROM app_integration_approvals a JOIN apps ap ON ap.id = a.app_id JOIN spaces sp ON sp.id = ap.space_id WHERE sp.workspace_id = ? AND a.status = 'requested') +
   (SELECT count(*) FROM app_data_source_approvals a JOIN apps ap ON ap.id = a.app_id JOIN spaces sp ON sp.id = ap.space_id WHERE sp.workspace_id = ? AND a.status = 'requested')`, workspace, workspace).Scan(&out.Count)
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
