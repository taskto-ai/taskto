package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

var errMentionBinding = errors.New("conversation mention binding refused")

const maxMentionBindings = 10000

func (s *Service) bindMentions(ctx context.Context, conversationID, agentID, senderID int64, requestID string, recipients []int64) ([]int64, error) {
	if conversationID <= 0 || agentID <= 0 || senderID <= 0 || requestID == "" || len(requestID) > maxRequestIDLen || !printableASCII(requestID) || len(recipients) > 20 {
		return nil, errMentionBinding
	}
	for _, id := range recipients {
		if id <= 0 {
			return nil, errMentionBinding
		}
	}
	if recipients == nil {
		recipients = []int64{}
	}
	encoded, err := json.Marshal(recipients)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_mention_bindings (conversation_id, agent_id, request_id, sender_id, recipients)
		SELECT id, agent_id, ?, ?, ? FROM conversations
		WHERE id = ? AND agent_id = ? AND
		(SELECT count(*) FROM conversation_mention_bindings WHERE conversation_id = ?) < ?
		ON CONFLICT (conversation_id, agent_id, request_id) DO NOTHING`,
		requestID, senderID, string(encoded), conversationID, agentID, conversationID, maxMentionBindings)
	if err != nil {
		return nil, fmt.Errorf("bind mentions: %w", err)
	}
	var stored string
	err = tx.QueryRowContext(ctx, `SELECT b.recipients FROM conversation_mention_bindings b
		JOIN conversations c ON c.id = b.conversation_id AND c.agent_id = b.agent_id
		WHERE b.conversation_id = ? AND b.agent_id = ? AND b.request_id = ? AND b.sender_id = ?`,
		conversationID, agentID, requestID, senderID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errMentionBinding
	}
	if err != nil {
		return nil, err
	}
	var result []int64
	if err := json.Unmarshal([]byte(stored), &result); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}
