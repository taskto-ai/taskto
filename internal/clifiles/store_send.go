package clifiles

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/spacedeletion"
	"taskto.ai/taskto/internal/suspension"
)

var errPurging = errors.New("a space of the working folder is being purged")

func (s *Service) replaceCopies(ctx context.Context, t Turn, drop, gone []int64, fresh []*spacePlan) error {
	if len(drop) == 0 && len(gone) == 0 && len(fresh) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := refusePurging(ctx, tx, t.Workspace, fresh); err != nil {
			return err
		}
		if err := deleteCopiesTx(ctx, tx, drop); err != nil {
			return err
		}
		for _, id := range gone {
			if _, err := tx.ExecContext(ctx, `UPDATE cli_file_copies SET ready = 0 WHERE id = ?`, id); err != nil {
				return err
			}
		}
		for _, p := range fresh {
			r := p.row
			if _, err := tx.ExecContext(ctx, `DELETE FROM cli_file_copies WHERE conversation_id = ? AND space_id = ?`, t.Conversation, r.space); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, last_used, node_id)
				VALUES (?, ?, ?, ?, ?, ?, nullif(?, 0)) RETURNING id`, t.Conversation, r.space, r.generation, r.folder, p.head, s.stamp(), t.Node).Scan(&r.id); err != nil {
				return err
			}
		}
		return nil
	})
}

func refusePurging(ctx context.Context, tx *sql.Tx, workspace int64, fresh []*spacePlan) error {
	if len(fresh) == 0 {
		return nil
	}
	suspended, err := suspension.Is(ctx, tx, workspace)
	if err != nil {
		return err
	}
	if suspended {
		return errPurging
	}
	for _, p := range fresh {
		purging, err := spacedeletion.Purging(ctx, tx, p.row.space, p.row.generation)
		if err != nil {
			return err
		}
		if purging {
			return errPurging
		}
	}
	return nil
}

func (s *Service) oldestElsewhere(ctx context.Context, user, except int64) ([]int64, error) {
	rs, err := s.o.DB.QueryContext(ctx, `SELECT f.conversation_id FROM cli_file_copies f JOIN conversations c ON c.id = f.conversation_id
		WHERE c.owner_id = ? AND f.conversation_id <> ? GROUP BY f.conversation_id ORDER BY max(f.last_used), f.conversation_id`, user, except)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rs.Err()
}

func (s *Service) lastUsed(ctx context.Context, conversation int64) (time.Time, bool, error) {
	var last sql.NullString
	if err := s.o.DB.QueryRowContext(ctx, `SELECT max(last_used) FROM cli_file_copies WHERE conversation_id = ?`, conversation).Scan(&last); err != nil || !last.Valid {
		return time.Time{}, false, err
	}
	at, err := time.Parse(timeFormat, last.String)
	return at, err == nil, err
}
