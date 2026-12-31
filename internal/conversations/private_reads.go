package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
)

type PrivateReads string

const (
	PrivateReadsNone     PrivateReads = "none"
	PrivateReadsPossible PrivateReads = "possible"
	PrivateReadsRead     PrivateReads = "read"
)

var privateReadLevels = []PrivateReads{PrivateReadsNone, PrivateReadsPossible, PrivateReadsRead}

type PrivateReadsCause string

const (
	PrivateReadsFilesSent  PrivateReadsCause = "files_sent"
	PrivateReadsUnrecorded PrivateReadsCause = "unrecorded"
)

type privateMarks struct{ read, filesSent, unrecorded bool }

func (m privateMarks) level() PrivateReads {
	switch {
	case m.read:
		return PrivateReadsRead
	case m.filesSent || m.unrecorded:
		return PrivateReadsPossible
	}
	return PrivateReadsNone
}

func (m privateMarks) causes() []PrivateReadsCause {
	causes := []PrivateReadsCause{}
	if m.filesSent {
		causes = append(causes, PrivateReadsFilesSent)
	}
	if m.unrecorded {
		causes = append(causes, PrivateReadsUnrecorded)
	}
	return causes
}

func (m privateMarks) with(o privateMarks) privateMarks {
	return privateMarks{m.read || o.read, m.filesSent || o.filesSent, m.unrecorded || o.unrecorded}
}

func privateMarksOf(ctx context.Context, q Querier, id int64) (privateMarks, error) {
	var m privateMarks
	err := q.QueryRowContext(ctx, `SELECT was_read, files_sent, unrecorded FROM conversation_private_reads WHERE conversation_id = ?`, id).
		Scan(&m.read, &m.filesSent, &m.unrecorded)
	if errors.Is(err, sql.ErrNoRows) {
		return privateMarks{unrecorded: true}, nil
	}
	return m, err
}

func ConfirmPrivateReads(ctx context.Context, q Querier, id int64, seen PrivateReads) error {
	if seen == "" {
		seen = PrivateReadsNone
	}
	if !slices.Contains(privateReadLevels, seen) {
		return apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, `private_reads must be "none", "possible" or "read"`)
	}
	m, err := privateMarksOf(ctx, q, id)
	if err != nil {
		return err
	}
	if slices.Index(privateReadLevels, m.level()) > slices.Index(privateReadLevels, seen) {
		return apierr.New(http.StatusConflict, apierr.CodeConversationPrivateReadsUnseen,
			"the agent read, or may have read, the owner's private space in this conversation: read share-availability, tell the owner, and send its private_reads")
	}
	return nil
}

func NotePrivateRead(ctx context.Context, sqlDB *sql.DB, conversation int64) error {
	return raisePrivateMarks(ctx, sqlDB, conversation, privateMarks{read: true})
}

func NotePrivateFilesSent(ctx context.Context, sqlDB *sql.DB, conversation int64) error {
	return raisePrivateMarks(ctx, sqlDB, conversation, privateMarks{filesSent: true})
}

func (s *Service) MayReadPrivateSpace(ctx context.Context, conversation int64) error {
	return NotePrivateFilesSent(ctx, s.db, conversation)
}

func raisePrivateMarks(ctx context.Context, sqlDB *sql.DB, conversation int64, marks privateMarks) error {
	now, err := privateMarksOf(ctx, sqlDB, conversation)
	if err != nil || now.with(marks) == now {
		return err
	}
	return db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		return raisePrivateMarksIn(ctx, conn, conversation, marks)
	})
}

func raisePrivateMarksIn(ctx context.Context, e interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, conversation int64, marks privateMarks) error {
	_, err := e.ExecContext(ctx, `INSERT INTO conversation_private_reads (conversation_id, was_read, files_sent, unrecorded)
		SELECT id, ?2, ?3, 1 FROM conversations WHERE id = ?1
		ON CONFLICT (conversation_id) DO UPDATE SET was_read = max(was_read, ?2), files_sent = max(files_sent, ?3), unrecorded = max(unrecorded, ?4)`,
		conversation, marks.read, marks.filesSent, marks.unrecorded)
	return err
}

func (s *Service) receivePrivateReads(ctx context.Context, receiver int64, sources []int64) error {
	if len(sources) == 0 {
		return nil
	}
	ids, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	var m privateMarks
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(coalesce(p.was_read, 0)), 0), coalesce(max(coalesce(p.files_sent, 0)), 0), coalesce(max(coalesce(p.unrecorded, 1)), 0)
		FROM conversations c LEFT JOIN conversation_private_reads p ON p.conversation_id = c.id
		WHERE c.id IN (SELECT value FROM json_each(?))`, string(ids)).Scan(&m.read, &m.filesSent, &m.unrecorded); err != nil {
		return err
	}
	return raisePrivateMarks(ctx, s.db, receiver, m)
}

func inheritPrivateReads(ctx context.Context, tx *sql.Tx, from, to int64) error {
	m, err := privateMarksOf(ctx, tx, from)
	if err != nil {
		return err
	}
	return raisePrivateMarksIn(ctx, tx, to, m)
}

func notePrivateApp(ctx context.Context, tx *sql.Tx, id int64, st Start) error {
	if st.Origin.Kind != "app" {
		return nil
	}
	m := privateMarks{unrecorded: st.PromptSpace == 0}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE id IN (?, ?) AND kind = ?)`,
		st.Origin.SpaceID, st.PromptSpace, access.Private).Scan(&m.read); err != nil {
		return err
	}
	return raisePrivateMarksIn(ctx, tx, id, m)
}
