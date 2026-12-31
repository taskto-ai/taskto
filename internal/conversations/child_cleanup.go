package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/schedule"
)

const pendingChildren = `SELECT owner_id, workspace_id FROM conversation_children WHERE ` + childOpen + `
 UNION SELECT owner_id, workspace_id FROM conversation_child_aborts
 UNION SELECT c.owner_id,c.workspace_id FROM conversation_delegations d JOIN conversations c ON c.id=d.parent_id
 WHERE d.joined=0 AND (` + liveChildAccount + ` OR EXISTS (SELECT 1 FROM conversation_children WHERE delegation=d.id))`

func (s *Service) cleanupChildren(ctx context.Context, j schedule.Job) error {
	rows, err := s.db.QueryContext(ctx, `SELECT a.child_id, a.agent_id, coalesce(nullif(a.submission,0), c.origin_submission, 0), coalesce(nullif(a.request_id,''), 'origin:child:' || a.child_id)
		FROM conversation_child_aborts a LEFT JOIN conversations c ON c.agent_id=a.agent_id
			AND c.origin='child:' || a.child_id AND c.origin_kind='child'
			AND c.owner_id=a.owner_id AND c.workspace_id=a.workspace_id
		WHERE a.owner_id=? AND a.workspace_id=?`, j.UserID, j.WorkspaceID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var runs []childRun
	for rows.Next() {
		r := childRun{state: "stopping"}
		if err := rows.Scan(&r.id, &r.child.AgentConversation, &r.submission, &r.request); err != nil {
			return err
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range runs {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 12*time.Second {
			break
		}
		step, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := errors.Join(s.abortChild(step, r), s.awaitChildTurn(step, r.id))
		cancel()
		if err != nil {
			continue
		}
		if err := s.underClaim(ctx, j, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "DELETE FROM conversation_child_aborts WHERE child_id=?", r.id)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func runtimeOutage(err error) bool {
	if !errors.Is(err, ErrRuntimeDown) || errors.Is(err, errSubmissionState) {
		return false
	}
	var status *agentrt.StatusError
	if !errors.As(err, &status) {
		return true
	}
	return status.Code == http.StatusBadGateway || status.Code == http.StatusServiceUnavailable || status.Code == http.StatusGatewayTimeout
}

func (s *Service) stepChild(ctx context.Context, j schedule.Job, id int64) error {
	step, cancel := context.WithTimeout(ctx, 8*time.Second)
	err := s.advanceChild(step, j, id)
	cancel()
	if errors.Is(err, schedule.ErrClaimLost) || ctx.Err() != nil {
		return err
	}
	if runtimeOutage(err) || errors.Is(err, errChildTurnRuns) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return s.underClaim(ctx, j, func(tx *sql.Tx) error {
		if err == nil {
			_, resetErr := tx.ExecContext(ctx, "UPDATE conversation_children SET failures=0 WHERE id=? AND failures>0", id)
			return resetErr
		}
		if _, err := tx.ExecContext(ctx, "UPDATE conversation_children SET failures=failures+1 WHERE id=? AND "+childOpen, id); err != nil {
			return err
		}
		_, stopErr := tx.ExecContext(ctx, `UPDATE conversation_children SET state='stopping',prompt=''
            WHERE id=? AND failures>=5 AND state IN ('starting','running')`, id)
		return stopErr
	})
}
