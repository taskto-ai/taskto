package notifications

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/access"
)

const (
	KindConversationFinished = "conversation_finished"
	KindConversationBrowser  = "conversation_browser"

	ResultFinished = "finished"
	ResultFailed   = "failed"
	ResultStopped  = "stopped"
)

func turnKind(kind string) bool {
	return kind == KindConversationFinished || kind == KindConversationBrowser
}

func (s *Service) turnStands(ctx context.Context, q access.Querier, n stored) (bool, error) {
	if !turnKind(n.kind) {
		return true, nil
	}
	if s.conversations == nil {
		return false, nil
	}
	return s.conversations.TurnStands(ctx, q, n.userID, n.ref)
}

func (s *Service) turnStandsNow(ctx context.Context, n stored) (bool, error) {
	if !turnKind(n.kind) {
		return true, nil
	}
	if s.conversations == nil {
		return false, nil
	}
	return s.conversations.TurnStandsNow(ctx, n.userID, n.ref)
}

func ReadTurnNotice(ctx context.Context, tx *sql.Tx, user int64, key string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notifications SET read_at = ?1
		WHERE user_id = ?2 AND kind IN (?3, ?4) AND dedupe_key = ?5 AND dedupe_key <> '' AND read_at IS NULL`,
		time.Now().UTC().Format(timeFormat), user, KindConversationFinished, KindConversationBrowser, key)
	return err
}

func (r *reader) turnNotice(ctx context.Context, n stored) (map[string]string, Target, bool, error) {
	if r.s.conversations == nil || n.ref.ConversationRuntime <= 0 {
		return nil, Target{}, false, nil
	}
	title, _, readable, err := r.s.conversations.ReadableIn(ctx, r.db, n.workspaceID, r.userID, n.ref.Conversation, n.ref.ConversationRuntime)
	if err != nil || !readable {
		return nil, Target{}, false, err
	}
	params := map[string]string{"title": title}
	if n.kind == KindConversationFinished {
		params["result"] = turnResult(n.ref.Result)
	} else {
		var waiting bool
		if err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_browser_waits WHERE conversation_id = ? AND run_id = ?)`,
			n.ref.Conversation, n.ref.Run).Scan(&waiting); err != nil {
			return nil, Target{}, false, err
		}
		params["state"] = "closed"
		if waiting {
			params["state"] = "waiting"
		}
	}
	return params, Target{Section: "conversations", Item: strconv.FormatInt(n.ref.Conversation, 10)}, true, nil
}

func turnResult(stored string) string {
	if stored == ResultFinished || stored == ResultStopped {
		return stored
	}
	return ResultFailed
}

func toldKind(kind, result string) string {
	if kind == KindConversationFinished && result != ResultFinished {
		return "conversation_" + result
	}
	return kind
}
