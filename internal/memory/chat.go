package memory

import (
	"context"
	"database/sql"
	"errors"
)

const (
	stateSent    = "sent"
	stateChanged = "changed"
	stateDeleted = "deleted"
	stateOff     = "off"
)

const givenWhere = `n.workspace_id = ?2 AND n.user_id = ?3
	AND (n.agent_profile_id IS NULL OR n.agent_profile_id = (SELECT profile_id FROM conversation_agents WHERE conversation_id = ?1))`

func Untaken(ctx context.Context, q Querier, c Chat) (untaken, notes bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT c.memory_taken = 0,
			`+enabledWhere+` AND EXISTS (SELECT 1 FROM memory_notes n WHERE `+givenWhere+`)
		FROM conversations c WHERE `+chatWhere, c.Conversation, c.Workspace, c.User).Scan(&untaken, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return untaken, untaken && notes, err
}

func (s *Service) Take(ctx context.Context, c Chat, give bool) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE conversations SET memory_taken = 1 WHERE id = ? AND workspace_id = ? AND owner_id = ? AND memory_taken = 0`,
			c.Conversation, c.Workspace, c.User)
		if err != nil {
			return err
		}
		if first, err := res.RowsAffected(); err != nil || first == 0 || !give {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_memory_notes (conversation_id, position, note_id, note_version, text)
			SELECT c.id, row_number() OVER (ORDER BY n.id) - 1, n.id, n.version, n.text
			FROM conversations c JOIN memory_notes n ON `+givenWhere+`
			WHERE c.owner_only_content = 1 AND `+enabledWhere+` AND `+chatWhere, c.Conversation, c.Workspace, c.User)
		return err
	})
}

func (s *Service) ForTurn(ctx context.Context, c Chat) (string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.text FROM conversations c
		JOIN conversation_memory_notes t ON t.conversation_id = c.id
		JOIN memory_notes n ON n.id = t.note_id AND n.version = t.note_version AND `+givenWhere+`
		WHERE c.owner_only_content = 1 AND `+enabledWhere+` AND `+chatWhere+` ORDER BY t.position`, c.Conversation, c.Workspace, c.User)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var notes []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return "", err
		}
		notes = append(notes, text)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return Block(notes)
}

func (s *Service) InChat(ctx context.Context, c Chat) (ChatNotes, error) {
	out := ChatNotes{Notes: []ChatNote{}}
	err := s.inReadTx(ctx, func(tx *sql.Tx) error {
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id = ? AND workspace_id = ? AND owner_id = ? AND trashed_at IS NULL)`,
			c.Conversation, c.Workspace, c.User).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return errNoConversation
		}
		on, err := Enabled(ctx, tx, c.Person)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT t.text, n.id IS NOT NULL, coalesce(n.version = t.note_version, 0)
			FROM conversation_memory_notes t LEFT JOIN memory_notes n ON n.id = t.note_id
			WHERE t.conversation_id = ? ORDER BY t.position`, c.Conversation)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var n ChatNote
			var kept, same bool
			if err := rows.Scan(&n.Text, &kept, &same); err != nil {
				return err
			}
			switch {
			case !kept:
				n.State, n.Text = stateDeleted, nil
			case !same:
				n.State = stateChanged
			case !on:
				n.State = stateOff
			default:
				n.State = stateSent
			}
			out.Notes = append(out.Notes, n)
		}
		return rows.Err()
	})
	return out, err
}
