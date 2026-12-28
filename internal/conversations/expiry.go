package conversations

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"
)

func (s *Service) StartTrashCleanup() {
	if s.agent != nil {
		s.StartExpirySweep(s.sweepTrash)
	}
}

func (s *Service) StartExpirySweep(sweep func(context.Context, time.Time) error) {
	s.goBackground(func() {
		tick := time.NewTicker(5 * time.Minute)
		defer tick.Stop()
		for {
			if err := sweep(s.closing, s.now()); err != nil && s.closing.Err() == nil {
				slog.Warn("conversations: trash cleanup incomplete, will retry")
			}
			select {
			case <-s.closing.Done():
				return
			case <-tick.C:
			}
		}
	})
}

func (s *Service) sweepTrash(ctx context.Context, now time.Time) error {
	var failed bool
	for range 32 {
		var c Owned
		retry := now.Add(time.Hour).UnixMilli()
		err := s.db.QueryRowContext(ctx, `UPDATE conversations SET purge_retry_at = ?1
			WHERE id = (SELECT c.id FROM conversations c
				WHERE c.trashed_at <= ?2 AND c.trashed_at + c.trash_paused_ms <= ?2
				AND c.trash_paused_at IS NULL
				AND EXISTS (SELECT 1 FROM users WHERE id = c.owner_id AND disabled_at IS NULL)
				AND EXISTS (SELECT 1 FROM memberships WHERE user_id = c.owner_id AND workspace_id = c.workspace_id)
				AND (c.purge_retry_at IS NULL OR c.purge_retry_at <= ?3)
				AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = c.owner_id)
				AND NOT EXISTS (SELECT 1 FROM conversation_members m WHERE m.conversation_id = c.id)
				ORDER BY c.trashed_at, c.id LIMIT 1)
			RETURNING id, agent_id`, retry, now.Add(-trashWindow).UnixMilli(), now.UnixMilli()).Scan(&c.ID, &c.AgentID)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if !s.purgeExpired(ctx, c.AgentID) {
			failed = true
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM conversations WHERE id = ? AND agent_id = ? AND purge_retry_at = ? AND trashed_at IS NOT NULL`, c.ID, c.AgentID, retry); err != nil {
			return err
		}
		if s.onArchive != nil {
			s.onArchive(c.ID)
		}
	}
	if failed {
		return errors.New("conversation cleanup pending")
	}
	return nil
}

func (s *Service) purgeExpired(ctx context.Context, agentID int64) bool {
	call, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	rt, err := s.agent(call)
	if err != nil {
		return false
	}
	purger, ok := rt.(Purger)
	return ok && PurgeConversation(call, purger, agentID) == nil
}
