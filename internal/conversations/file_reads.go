package conversations

import (
	"context"
	"database/sql"
	"net/http"

	"taskto.ai/taskto/internal/db"
)

const maxFileReads = 1000

type ConversationFileRead struct {
	Ref         string  `json:"ref"`
	Source      string  `json:"source"`
	ModifiedAt  *string `json:"modified_at"`
	RetrievedAt string  `json:"retrieved_at"`
}

type ConversationFileReads struct {
	Reads []ConversationFileRead `json:"reads"`
}

func RecordFileReads(ctx context.Context, sqlDB *sql.DB, p Principal, reads ...ConversationFileRead) (bool, error) {
	if len(reads) == 0 {
		return true, nil
	}
	var recorded bool
	err := db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations
			WHERE id = ?1 AND workspace_id = ?2 AND owner_id = ?3 AND owner_only_content = 1
			AND trashed_at IS NULL AND archived_at IS NULL AND tools_held = 0
			AND NOT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?1)
			AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
			            WHERE m.workspace_id = ?2 AND m.user_id = ?3 AND u.disabled_at IS NULL))`,
			p.Conversation, p.Workspace, p.User).Scan(&held); err != nil || !held {
			return err
		}
		for _, r := range reads {
			if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_file_reads (conversation_id, ref, source, modified_at, retrieved_at)
				VALUES (?1, ?2, ?3, ?4, ?5)
				ON CONFLICT (conversation_id, ref) DO UPDATE SET source = excluded.source, modified_at = excluded.modified_at,
					retrieved_at = excluded.retrieved_at
				WHERE excluded.retrieved_at >= conversation_file_reads.retrieved_at`,
				p.Conversation, r.Ref, r.Source, r.ModifiedAt, r.RetrievedAt); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM conversation_file_reads WHERE conversation_id = ?1 AND ref NOT IN (
			SELECT ref FROM conversation_file_reads WHERE conversation_id = ?1 ORDER BY retrieved_at DESC, ref LIMIT ?2)`,
			p.Conversation, maxFileReads); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		recorded = true
		return nil
	})
	return recorded, err
}

func (s *Service) FileReads(ctx context.Context, workspace, owner, conversation int64) ([]ConversationFileRead, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.ref, r.source, r.modified_at, r.retrieved_at
		FROM conversation_file_reads r JOIN conversations c ON c.id = r.conversation_id
		WHERE r.conversation_id = ?1 AND c.workspace_id = ?2 AND c.owner_id = ?3 AND c.trashed_at IS NULL
		ORDER BY r.retrieved_at DESC, r.ref`, conversation, workspace, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConversationFileRead{}
	for rows.Next() {
		var r ConversationFileRead
		if err := rows.Scan(&r.Ref, &r.Source, &r.ModifiedAt, &r.RetrievedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) handleFileReads(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	user, workspace := caller(r)
	reads, err := s.FileReads(r.Context(), workspace, user, c.ID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ConversationFileReads{Reads: reads})
}
