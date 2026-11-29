package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type sendKey struct {
	conversation int64
	request      string
}

func (s *Service) sentBefore(ctx context.Context, conversation int64, request string) (int64, []LinkSkip, bool, error) {
	var submission int64
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT submission_id, skipped FROM conversation_send_results
		WHERE conversation_id = ? AND request_id = ?`, conversation, request).Scan(&submission, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	var skipped []LinkSkip
	if err := json.Unmarshal([]byte(raw), &skipped); err != nil {
		return 0, nil, false, err
	}
	return submission, skipped, true, nil
}

func (s *Service) rememberSend(ctx context.Context, conversation int64, request string, submission int64, skipped []LinkSkip) error {
	raw, err := json.Marshal(append([]LinkSkip{}, skipped...))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO conversation_send_results (conversation_id, request_id, submission_id, skipped)
		VALUES (?, ?, ?, ?) ON CONFLICT (conversation_id, request_id) DO NOTHING`, conversation, request, submission, string(raw))
	return err
}
