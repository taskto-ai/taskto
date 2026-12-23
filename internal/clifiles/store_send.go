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

func (s *Service) beginSend(ctx context.Context, t Turn, drop []int64, fresh []*spacePlan) (copyKey string, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if err := refusePurging(ctx, tx, t.Workspace, fresh); err != nil {
			return err
		}
		if err := deleteCopiesTx(ctx, tx, drop); err != nil {
			return err
		}
		if err := distrustFolder(ctx, tx, t.Conversation); err != nil {
			return err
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
		copyKey, err = copyKeyOf(ctx, tx, t.Conversation)
		return err
	})
	return copyKey, err
}

type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func copyKeyOf(ctx context.Context, db rowQueryer, conversation int64) (key string, err error) {
	err = db.QueryRowContext(ctx, `INSERT INTO cli_copy_keys (conversation_id) VALUES (?)
		ON CONFLICT (conversation_id) DO UPDATE SET conversation_id = excluded.conversation_id RETURNING copy_key`, conversation).Scan(&key)
	return key, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func distrustFolder(ctx context.Context, db execer, conversation int64) error {
	_, err := db.ExecContext(ctx, `UPDATE cli_file_copies SET ready = 0 WHERE conversation_id = ? AND ready <> 0`, conversation)
	return err
}

func (s *Service) trustAgain(ctx context.Context, rows []*copyRow) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTime)
	defer cancel()
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, r := range rows {
			if _, err := tx.ExecContext(ctx, `UPDATE cli_file_copies SET ready = ? WHERE id = ?`, r.ready, r.id); err != nil {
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

type folderUse struct {
	last     time.Time
	archived bool
}

func (s *Service) use(ctx context.Context, conversation int64) (folderUse, bool, error) {
	var last sql.NullString
	var u folderUse
	if err := s.o.DB.QueryRowContext(ctx, `SELECT max(last_used), EXISTS (SELECT 1 FROM conversations WHERE id = ? AND archived_at IS NOT NULL)
		FROM cli_file_copies WHERE conversation_id = ?`, conversation, conversation).Scan(&last, &u.archived); err != nil || !last.Valid {
		return folderUse{}, false, err
	}
	var err error
	u.last, err = time.Parse(timeFormat, last.String)
	return u, err == nil, err
}

func (s *Service) keptLongEnough(ctx context.Context, conversation int64) (bool, error) {
	u, ok, err := s.use(ctx, conversation)
	return ok && s.o.Now().Sub(u.last) >= s.o.Idle+keepUnsaved, err
}
