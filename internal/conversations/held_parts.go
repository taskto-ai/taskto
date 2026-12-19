package conversations

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/notifications"
)

const (
	HeldPartsShow         = "show"
	HeldPartsStopSharing  = "stop_sharing"
	heldPartsNoticeBatch  = 100
	heldPartsNoticePrefix = "held-parts:"
)

const heldPartsWhere = `c.owner_only_scan = 0 AND c.reader_hold_from IS NOT NULL AND c.reader_parts_shown_at IS NULL
	AND c.trashed_at IS NULL AND EXISTS (SELECT 1 FROM conversation_members x WHERE x.conversation_id = c.id)`

const heldPartsPendingSQL = `c.owner_id = ?1 AND ` + heldPartsWhere

func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

var errNoHeldParts = errors.New("the conversation has no hidden parts waiting for a choice")

type HeldPartsChoice struct {
	Choice string `json:"choice"`
}

func (s *Service) readerIDs(ctx context.Context, id int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id FROM conversation_members WHERE conversation_id = ? ORDER BY added_at, user_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var user int64
		if err := rows.Scan(&user); err != nil {
			return nil, err
		}
		out = append(out, user)
	}
	return out, rows.Err()
}

func (s *Service) showHeldParts(ctx context.Context, c Conversation, actor int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if actor != c.Owner.ID {
		return errNotFound
	}
	if err := stillReaches(ctx, tx, c, actor); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversations AS c SET reader_parts_shown_at = ?2
		WHERE c.id = ?1 AND `+heldPartsWhere, c.ID, stamp())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errNoHeldParts
	}
	if err := audit.Record(ctx, tx, audit.Event{Workspace: c.WorkspaceID, Action: audit.ConversationHeldPartsShown,
		TargetType: audit.TargetConversation, Target: c.ID}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) pendingChoice(ctx context.Context, c Conversation) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations c WHERE c.id = ?1 AND `+heldPartsWhere+`)`, c.ID).Scan(&pending)
	return pending, err
}

func (s *Service) stopSharingHeld(ctx context.Context, c Conversation, actor int64) ([]int64, error) {
	if actor != c.Owner.ID {
		return nil, errNotFound
	}
	pending, err := s.pendingChoice(ctx, c)
	if err != nil {
		return nil, err
	}
	if !pending {
		return nil, errNoHeldParts
	}
	readers, err := s.readerIDs(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	for _, reader := range readers {
		if err := s.unshare(ctx, c, actor, reader); err != nil && !errors.Is(err, errNotShared) {
			return readers, err
		}
	}
	return readers, nil
}

func (s *Service) handleHeldParts(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	var req HeldPartsChoice
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.Choice != HeldPartsShow && req.Choice != HeldPartsStopSharing {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, `choice must be "show" or "stop_sharing"`)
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
	user, _ := caller(r)
	var readers []int64
	var err error
	switch req.Choice {
	case HeldPartsShow:
		if readers, err = s.readerIDs(r.Context(), c.ID); err == nil {
			err = s.showHeldParts(r.Context(), c, user)
		}
	default:
		readers, err = s.stopSharingHeld(r.Context(), c, user)
	}
	if err == nil || req.Choice == HeldPartsStopSharing {
		for _, reader := range readers {
			s.endViewerStreams(c.ID, reader)
		}
	}
	switch {
	case errors.Is(err, errNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
	case errors.Is(err, errNoHeldParts):
		apierr.Write(w, http.StatusConflict, apierr.CodeConversationNoHeldParts, "no hidden parts of this conversation are waiting for a choice")
	case err != nil:
		serverError(w, r, err)
	default:
		current, err := s.reach(r.Context(), c.WorkspaceID, user, c.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, current)
	}
}

func (s *Service) noticeHeldParts(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var owner, workspace int64
	err = tx.QueryRowContext(ctx, `UPDATE conversations AS c SET held_parts_notified_at = ?2
		WHERE c.id = ?1 AND c.held_parts_notified_at IS NULL AND `+heldPartsWhere+`
		RETURNING owner_id, workspace_id`, id, stamp()).Scan(&owner, &workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := notifications.Add(ctx, tx, notifications.Notice{
		UserID: owner, WorkspaceID: workspace, Kind: notifications.KindConversationHeldParts,
		Ref: notifications.Ref{Conversation: id}, DedupeKey: heldPartsNoticePrefix + strconv.FormatInt(id, 10),
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) noticePendingHeldParts(ctx context.Context) error {
	var after int64
	for {
		rows, err := s.db.QueryContext(ctx, `SELECT c.id FROM conversations c
			WHERE c.id > ?1 AND c.held_parts_notified_at IS NULL AND `+heldPartsWhere+` ORDER BY c.id LIMIT ?2`, after, heldPartsNoticeBatch)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			if err := s.noticeHeldParts(ctx, id); err != nil {
				return err
			}
			after = id
		}
	}
}

func (s *Service) noticeAfterClassifying(ctx context.Context, id int64) {
	if err := s.noticeHeldParts(ctx, id); err != nil && ctx.Err() == nil {
		slog.Warn("conversations: telling an owner about hidden parts is incomplete, will retry", "conversation", id, "err", err)
	}
}
