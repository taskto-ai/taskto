package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
)

type PrivateReads string

const (
	PrivateReadsNone     PrivateReads = "none"
	PrivateReadsPossible PrivateReads = "possible"
	PrivateReadsRead     PrivateReads = "read"
)

var privateReadLevels = []PrivateReads{PrivateReadsNone, PrivateReadsPossible, PrivateReadsRead}

func privateReadsOf(ctx context.Context, q Querier, id int64) (PrivateReads, error) {
	var level int
	if err := q.QueryRowContext(ctx, `SELECT private_reads FROM conversations WHERE id = ?`, id).Scan(&level); err != nil {
		return "", err
	}
	return privateReadLevels[level], nil
}

func NotePrivateReads(ctx context.Context, sqlDB *sql.DB, conversation int64, reads PrivateReads) error {
	return raisePrivateReads(ctx, sqlDB, conversation, slices.Index(privateReadLevels, reads))
}

func (s *Service) MayReadPrivateSpace(ctx context.Context, conversation int64) error {
	return NotePrivateReads(ctx, s.db, conversation, PrivateReadsPossible)
}

func raisePrivateReads(ctx context.Context, sqlDB *sql.DB, conversation int64, level int) error {
	var lower bool
	if err := sqlDB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id = ? AND private_reads < ?)`,
		conversation, level).Scan(&lower); err != nil || !lower {
		return err
	}
	return db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `UPDATE conversations SET private_reads = ?2 WHERE id = ?1 AND private_reads < ?2`, conversation, level)
		return err
	})
}

func (s *Service) receivePrivateReads(ctx context.Context, receiver int64, sources []int64) error {
	if len(sources) == 0 {
		return nil
	}
	ids, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	var level int
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(private_reads), 0) FROM conversations
		WHERE id IN (SELECT value FROM json_each(?))`, string(ids)).Scan(&level); err != nil {
		return err
	}
	return raisePrivateReads(ctx, s.db, receiver, level)
}

func inheritPrivateReads(ctx context.Context, tx *sql.Tx, from, to int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE conversations SET private_reads = max(private_reads,
		coalesce((SELECT f.private_reads FROM conversations f WHERE f.id = ?2), 0)) WHERE id = ?1`, to, from)
	return err
}

func notePrivateApp(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE conversations SET private_reads = 2 WHERE id = ?1 AND origin_kind = 'app'
		AND EXISTS (SELECT 1 FROM spaces sp WHERE sp.id = origin_space_id AND sp.kind = ?2)`, id, access.Private)
	return err
}
