package clifiles

import (
	"context"
	"database/sql"
	"time"
)

func (s *Service) insertCopy(ctx context.Context, conversation int64, r *copyRow, head string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cli_file_copies WHERE conversation_id = ? AND space_id = ?`, conversation, r.space); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, last_used)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, conversation, r.space, r.generation, r.folder, head, s.stamp()).Scan(&r.id)
	})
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

func (s *Service) idleSince(ctx context.Context, before time.Time) ([]int64, error) {
	rs, err := s.o.DB.QueryContext(ctx, `SELECT conversation_id FROM cli_file_copies GROUP BY conversation_id HAVING max(last_used) < ? ORDER BY conversation_id`,
		before.UTC().Format(timeFormat))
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
