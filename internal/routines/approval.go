package routines

import "context"

func (s *Service) NoteApprovalRefused(ctx context.Context, workspace, user, conversation int64, class string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE routine_runs SET refused_class = ?
		WHERE refused_class = '' AND state IN ('starting', 'running') AND conversation_id = ?
		AND routine_id IN (SELECT r.id FROM routines r JOIN conversations c ON c.origin_routine_id = r.id
			WHERE c.id = ? AND c.origin_kind = 'routine' AND c.origin = 'routine-run:' || routine_runs.id
			AND c.workspace_id = ? AND c.owner_id = ? AND r.workspace_id = ? AND r.owner_id = ?)`,
		class, conversation, conversation, workspace, user, workspace, user)
	return err
}
