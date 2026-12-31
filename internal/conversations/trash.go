package conversations

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

const trashWindow = 30 * 24 * time.Hour

type TrashItem struct {
	ID            int64  `json:"id"`
	Title         string `json:"title"`
	TrashedAt     string `json:"trashed_at"`
	RestoreBefore string `json:"restore_before"`
}

type TrashList struct {
	Conversations []TrashItem `json:"conversations" apitypes:"nonnull"`
}

const trashOwner = `c.owner_id = ?1 AND ` + memberWhere + `
	AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = c.owner_id)
	AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id)`

const recoverable = `c.purge_retry_at IS NULL AND c.trash_paused_at IS NULL AND c.trashed_at + c.trash_paused_ms > round(unixepoch('subsec') * 1000) - ?3`

func (s *Service) handleTrashList(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	rows, err := s.db.QueryContext(r.Context(), `SELECT c.id, c.title, c.trashed_at, c.trash_paused_ms `+reachFrom+`
		WHERE `+trashOwner+` AND `+recoverable+` ORDER BY c.trashed_at DESC, c.id DESC`, user, workspace, trashWindow.Milliseconds())
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	list := TrashList{Conversations: []TrashItem{}}
	for rows.Next() {
		var c TrashItem
		var at, paused int64
		if err := rows.Scan(&c.ID, &c.Title, &at, &paused); err != nil {
			serverError(w, r, err)
			return
		}
		when := time.UnixMilli(at).UTC()
		c.TrashedAt = when.Format(time.RFC3339Nano)
		c.RestoreBefore = time.UnixMilli(at + paused).UTC().Add(trashWindow).Format(time.RFC3339Nano)
		list.Conversations = append(list.Conversations, c)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) handleRestore(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	id, err := strconv.ParseInt(r.PathValue("conversation"), 10, 64)
	if err != nil || id < 1 {
		trashMissing(w)
		return
	}
	err = s.inTx(r.Context(), func(tx *sql.Tx) error {
		var workspaceID int64
		err := tx.QueryRowContext(r.Context(), `UPDATE conversations SET trashed_at = NULL, trash_paused_ms = 0
			WHERE id IN (SELECT c.id `+reachFrom+` WHERE c.id = ?4 AND `+trashOwner+` AND `+recoverable+`) RETURNING workspace_id`,
			user, workspace, trashWindow.Milliseconds(), id).Scan(&workspaceID)
		if err != nil {
			return err
		}
		return audit.Record(r.Context(), tx, audit.Event{Workspace: workspaceID, Action: audit.ConversationRestored,
			TargetType: audit.TargetConversation, Target: id})
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		trashMissing(w)
	case err != nil:
		serverError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func trashMissing(w http.ResponseWriter) {
	apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
}

func (s *Service) handleTrash(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	release, ok := s.changeSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer release()
	if !s.stillReadable(w, r, c) {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.readyWait)
	defer cancel()
	busy, err := s.trashBusy(ctx, rt, c)
	if err := cmp.Or(err, ctx.Err()); err != nil {
		notReady(w, r, "it is unknown whether the conversation to trash is in use", err, "conversation", c.ID)
		return
	}
	if !busy {
		err = s.moveToTrash(ctx, c)
		if err == nil {
			s.interruptConversation(c.ID)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			serverError(w, r, err)
			return
		}
		if !s.stillReadable(w, r, c) {
			return
		}
	}
	apierr.Write(w, http.StatusConflict, apierr.CodeConversationBusy, "the conversation is shared or in use")
}

func (s *Service) trashBusy(ctx context.Context, rt Runtime, c Conversation) (bool, error) {
	if shared, err := s.hasOtherPeople(ctx, c.ID); err != nil || shared {
		return shared, err
	}
	if s.questions != nil {
		questions, err := s.questions.Questions(ctx, c.Owner.ID, c.ID)
		if err != nil || len(questions) > 0 {
			return true, err
		}
	}
	return rt.Busy(ctx, c.agentID)
}

func (s *Service) moveToTrash(ctx context.Context, c Conversation) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE conversations SET trashed_at = round(unixepoch('subsec') * 1000)
			WHERE id IN (SELECT c.id `+reachFrom+`
				WHERE c.id = ?3 AND c.agent_id = ?4 AND c.trashed_at IS NULL AND `+trashOwner+`
				AND NOT EXISTS (SELECT 1 FROM continue_attempts a WHERE a.conversation_id = c.id AND a.ended_at IS NULL)
				AND NOT EXISTS (SELECT 1 FROM node_turns t WHERE t.conversation_id = c.id AND t.ended_at IS NULL)
				AND NOT EXISTS (SELECT 1 FROM routine_runs rr
					WHERE rr.routine_id = c.origin_routine_id AND rr.state IN ('starting', 'running')
					AND c.origin IN ('routine-run:' || rr.id, 'routine-now:' || rr.id))
				AND NOT EXISTS (SELECT 1 FROM conversation_children b
					WHERE c.origin_kind = 'child' AND c.origin = 'child:' || b.id AND b.owner_id = c.owner_id
					AND b.workspace_id = c.workspace_id AND b.state IN ('starting', 'running', 'stopping'))
				AND NOT EXISTS (SELECT 1 FROM app_agent_turns t JOIN app_effects e ON e.id = t.effect_id
					WHERE t.conversation_id = c.id AND t.state = 'started' AND e.state IN ('pending', 'running')))
			RETURNING id`, c.Owner.ID, c.WorkspaceID, c.ID, c.agentID).Scan(&c.ID)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: c.WorkspaceID, Action: audit.ConversationTrashed,
			TargetType: audit.TargetConversation, Target: c.ID})
	})
}

func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
