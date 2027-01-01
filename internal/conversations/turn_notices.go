package conversations

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/notifications"
)

const (
	longTurn          = 3 * time.Minute
	turnNoticeLook    = 4 * time.Second
	turnNoticeQuiet   = 30 * time.Second
	turnNoticeSweep   = time.Hour
	turnNoticeKeep    = 30 * 24 * time.Hour
	turnNoticeUnsent  = 2 * time.Minute
	turnNoticeTimeout = 3 * time.Second
)

type runsRuntime interface {
	Runs(ctx context.Context, conversation, after, since int64) (agentrt.Runs, error)
}

type watchedChat struct {
	Principal
	since, marked, handled, closed int64
	open                           []int64
}

func (s *Service) StartTurnNotices() {
	if s.agent == nil {
		return
	}
	s.goBackground(func() {
		if !s.pause(turnNoticeQuiet) {
			return
		}
		var swept time.Time
		for {
			if time.Since(swept) >= turnNoticeSweep {
				if err := s.sweepTurnNotices(s.closing); err == nil {
					swept = time.Now()
				} else if s.closing.Err() == nil {
					slog.Warn("conversations: removing old records of runs", "err", err)
				}
			}
			if err := s.checkTurnNotices(s.closing); err != nil && s.closing.Err() == nil {
				slog.Warn("conversations: looking for runs that ended", "err", err)
			}
			if !s.pause(turnNoticeLook) {
				return
			}
		}
	})
}

func (s *Service) pause(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-s.closing.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Service) sweepTurnNotices(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM conversation_run_notices WHERE handled_at < ?`, s.now().Add(-turnNoticeKeep).UnixMilli())
	return err
}

func (s *Service) watchRuns(ctx context.Context, q execer, conversation int64) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO conversation_run_state (conversation_id, watched, since, marked_at)
		SELECT id, 1, ?1, ?1 FROM conversations
		WHERE id = ?2 AND (origin_kind = 'routine' OR origin_kind IS NULL AND account_tools <> 'never')
		ON CONFLICT DO UPDATE SET watched = 1, since = coalesce(since, excluded.since), marked_at = excluded.marked_at`,
		s.now().UnixMilli(), conversation)
	return err
}

func (s *Service) watchContinued(ctx context.Context, conversation int64) func(*sql.Tx, string) error {
	return func(tx *sql.Tx, _ string) error { return s.watchRuns(ctx, tx, conversation) }
}

func (s *Service) unwatchRuns(ctx context.Context, c watchedChat) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversation_run_state SET watched = 0 WHERE conversation_id = ? AND marked_at = ? AND marked_at < ?`,
		c.Conversation, c.marked, s.now().Add(-turnNoticeUnsent).UnixMilli())
	return err
}

func (s *Service) watchedChats(ctx context.Context) ([]watchedChat, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.id, c.agent_id, c.workspace_id, c.owner_id, w.since, w.marked_at, w.handled_run, w.closed_until, coalesce(n.run_id, 0)
		FROM conversation_run_state w JOIN conversations c ON c.id = w.conversation_id
		LEFT JOIN conversation_run_notices n ON n.conversation_id = w.conversation_id AND n.closed_at IS NULL
		WHERE w.watched = 1 ORDER BY w.conversation_id, n.run_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var chats []watchedChat
	for rows.Next() {
		var c watchedChat
		var open int64
		if err := rows.Scan(&c.Conversation, &c.AgentConversation, &c.Workspace, &c.User, &c.since, &c.marked, &c.handled, &c.closed, &open); err != nil {
			return nil, err
		}
		if len(chats) == 0 || chats[len(chats)-1].Conversation != c.Conversation {
			chats = append(chats, c)
		}
		if open != 0 {
			last := &chats[len(chats)-1]
			last.open = append(last.open, open)
		}
	}
	return chats, rows.Err()
}

func (s *Service) checkTurnNotices(ctx context.Context) error {
	chats, err := s.watchedChats(ctx)
	if err != nil || len(chats) == 0 {
		return err
	}
	var failures error
	for _, c := range chats {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failures = errors.Join(failures, s.lookAtRuns(ctx, c))
	}
	return failures
}

func (s *Service) runsAfter(ctx context.Context, conversation, after, since int64) (agentrt.Runs, error) {
	if s.agent == nil {
		return agentrt.Runs{}, ErrRuntimeDown
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return agentrt.Runs{}, err
	}
	r, ok := rt.(runsRuntime)
	if !ok {
		return agentrt.Runs{}, ErrRuntimeDown
	}
	ctx, cancel := context.WithTimeout(ctx, turnNoticeTimeout)
	defer cancel()
	found, err := r.Runs(ctx, conversation, after, since)
	if err != nil {
		return agentrt.Runs{}, runtimeError(ctx, err)
	}
	return found, nil
}

func (s *Service) lookAtRuns(ctx context.Context, c watchedChat) error {
	after := c.handled
	if len(c.open) > 0 {
		after = min(after, c.open[0]-1)
	}
	found, err := s.runsAfter(ctx, c.AgentConversation, after, c.since)
	if errors.Is(err, ErrGone) {
		return s.unwatchRuns(ctx, c)
	}
	if err != nil {
		return err
	}
	for _, run := range found.Runs {
		if run.ID > c.handled {
			if err := s.handleRun(ctx, c, found, run); err != nil {
				return err
			}
			continue
		}
		if slices.Contains(c.open, run.ID) {
			if err := s.closeAnswered(ctx, c, found, run); err != nil {
				return err
			}
		}
	}
	if found.Pending {
		return nil
	}
	return s.unwatchRuns(ctx, c)
}

func ownersMessage(m agentrt.RunMessage, owner int64) bool {
	return m.Author == owner && !m.ByServer && !strings.HasPrefix(m.RequestID, jobRequestPrefix)
}

type ownership struct {
	own, foreign, resumed bool
}

func ownershipOf(found agentrt.Runs, run, owner int64) ownership {
	var o ownership
	for _, m := range found.Messages {
		if m.Run != run {
			continue
		}
		switch {
		case m.Continued && m.Automatic:
			o.resumed = true
		case m.Continued, ownersMessage(m, owner):
			o.own = true
		case m.ByServer || m.Author == 0:
			o.foreign = true
		}
	}
	return o
}

func ownerWroteAfter(found agentrt.Runs, owner, after int64) bool {
	return after > 0 && slices.ContainsFunc(found.Messages, func(m agentrt.RunMessage) bool {
		return m.ID > after && (ownersMessage(m, owner) || m.Continued && !m.Automatic)
	})
}

func resumedNext(found agentrt.Runs, run int64) bool {
	at := slices.IndexFunc(found.Messages, func(m agentrt.RunMessage) bool { return m.Automatic && m.ID > run })
	return at >= 0 && !slices.ContainsFunc(found.Messages, func(m agentrt.RunMessage) bool {
		next := found.Messages[at].Run
		return m.Run > run && (next == 0 || m.Run < next)
	})
}

type handledRun struct {
	agentrt.SettledRun
	ended  time.Time
	ran    time.Duration
	result TurnResult
	own    bool
}

func (s *Service) handleRun(ctx context.Context, c watchedChat, found agentrt.Runs, run agentrt.SettledRun) error {
	childAsks, err := s.childAsks(ctx, c.Principal, delegationsOf(found, run.ID))
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		moved, err := tx.ExecContext(ctx, `UPDATE conversation_run_state SET handled_run = ? WHERE conversation_id = ? AND handled_run < ?`,
			run.ID, c.Conversation, run.ID)
		if err != nil {
			return err
		}
		if n, err := moved.RowsAffected(); err != nil || n == 0 {
			return err
		}
		r, err := s.readRun(ctx, tx, c, found, run)
		if err != nil {
			return err
		}
		goesOn, told, err := s.goesOnAfterLimit(ctx, tx, c.Principal, found, r)
		if err != nil {
			return err
		}
		var tell, waiting bool
		if (r.own || r.HandedOver > 0) && !goesOn && !told && r.ended.UnixMilli() >= c.since && r.ended.UnixMilli() > c.closed {
			if tell, waiting, err = s.dueNotice(ctx, tx, c, found, r); err != nil {
				return err
			}
			tell = tell && r.own && (waiting || !childAsks)
		}
		now := s.now().UnixMilli()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO conversation_run_notices (conversation_id, run_id, handled_at, ended_at, ran_ms, own, handed_over, goes_on, waiting_since, closed_at)
			VALUES (?1, ?2, ?3, ?4, ?5, ?6, nullif(?7, 0), ?8, CASE WHEN ?9 THEN ?3 END, CASE WHEN NOT ?10 THEN ?3 END)`,
			c.Conversation, run.ID, now, r.ended.UnixMilli(), r.ran.Milliseconds(), r.own, r.HandedOver, goesOn, waiting, waiting || tell); err != nil {
			return err
		}
		if !tell {
			return nil
		}
		return notifications.Add(ctx, tx, runNotice(c.Principal, r, waiting))
	})
}

func (s *Service) readRun(ctx context.Context, tx *sql.Tx, c watchedChat, found agentrt.Runs, run agentrt.SettledRun) (handledRun, error) {
	r := handledRun{SettledRun: run, ended: s.now(), result: settledOutcome(run.Status, run.Reason, run.Outcome).Result}
	if run.EndedAt > 0 {
		r.ended = time.UnixMilli(run.EndedAt)
		if run.StartedAt > 0 {
			r.ran = max(0, time.Duration(run.EndedAt-run.StartedAt)*time.Millisecond)
		}
	}
	if c.closed > 0 && run.StartedAt <= c.closed {
		r.HandedOver = 0
	}
	o := ownershipOf(found, run.ID, c.User)
	r.own = o.own
	if o.resumed {
		before, err := earlierPart(ctx, tx, c, run.ID)
		if err != nil {
			return r, err
		}
		r.own = r.own || before.own
		r.ran += before.ran
		r.HandedOver = cmp.Or(r.HandedOver, before.HandedOver)
	}
	r.own = r.own && !o.foreign
	if ownerWroteAfter(found, c.User, r.HandedOver) {
		r.HandedOver = 0
	}
	return r, nil
}

func earlierPart(ctx context.Context, tx *sql.Tx, c watchedChat, run int64) (handledRun, error) {
	var part handledRun
	var ended, ms int64
	var goesOn bool
	err := tx.QueryRowContext(ctx, `SELECT own, coalesce(handed_over, 0), ended_at, ran_ms, goes_on FROM conversation_run_notices
		WHERE conversation_id = ? AND run_id < ? ORDER BY run_id DESC LIMIT 1`, c.Conversation, run).Scan(&part.own, &part.HandedOver, &ended, &ms, &goesOn)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !goesOn {
		return handledRun{}, nil
	}
	if ended <= c.closed {
		part.HandedOver = 0
	}
	part.ran = time.Duration(ms) * time.Millisecond
	return part, err
}

func (s *Service) goesOnAfterLimit(ctx context.Context, tx *sql.Tx, p Principal, found agentrt.Runs, r handledRun) (goesOn, told bool, err error) {
	if r.result != TurnLimit {
		return false, false, nil
	}
	err = tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM scheduled_jobs WHERE user_id = ?1 AND kind = ?2 AND dedupe_key = ?3 AND state IN ('pending', 'running'))
			OR EXISTS (SELECT 1 FROM continue_attempts WHERE conversation_id = ?4 AND wait_count > 0 AND created_at >= ?5 AND state NOT IN (?6, ?7)),
			EXISTS (SELECT 1 FROM notifications WHERE user_id = ?1 AND kind = ?8 AND json_extract(ref, '$.conversation') = ?4 AND created_at >= ?9)`,
		p.User, string(KindLimitWait), limitKey(p.Conversation), p.Conversation, r.ended.UnixMilli(), attemptRefused, attemptLost,
		notifications.KindLimitWaitEnded, r.ended.Add(-r.ran).UTC().Format("2006-01-02T15:04:05.000Z")).Scan(&goesOn, &told)
	return goesOn || resumedNext(found, r.ID), told, err
}

func (s *Service) dueNotice(ctx context.Context, tx *sql.Tx, c watchedChat, found agentrt.Runs, r handledRun) (tell, waiting bool, err error) {
	if _, _, err := s.PermissionOwner(ctx, tx, c.User, c.Conversation); errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	waiting = r.HandedOver > 0 && r.result != TurnStopped
	tell = waiting
	if !waiting && r.ran >= s.longTurn {
		tell = !ownerWroteAfter(found, c.User, r.End)
	}
	seen, err := seenSince(ctx, tx, c.Conversation, r.ended.UnixMilli())
	return tell && !seen, waiting, err
}

func seenSince(ctx context.Context, q access.Querier, conversation, ended int64) (bool, error) {
	var seen bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_run_state WHERE conversation_id = ? AND (in_front = 1 OR front_until >= ?))`,
		conversation, ended).Scan(&seen)
	return seen, err
}

func answersFrom(ctx context.Context, q access.Querier, conversation int64, run agentrt.SettledRun) (int64, error) {
	var after int64
	err := q.QueryRowContext(ctx, `SELECT CASE WHEN waiting_since IS NULL THEN ? ELSE handed_over END FROM conversation_run_notices
		WHERE conversation_id = ? AND run_id = ? AND closed_at IS NULL`, run.End, conversation, run.ID).Scan(&after)
	return after, err
}

func runKey(conversation, run int64) string { return fmt.Sprintf("%d:%d", conversation, run) }

func runNotice(p Principal, r handledRun, waiting bool) notifications.Notice {
	n := notifications.Notice{UserID: p.User, WorkspaceID: p.Workspace, Kind: notifications.KindConversationBrowser,
		Ref:       notifications.Ref{Conversation: p.Conversation, ConversationRuntime: p.AgentConversation, Run: r.ID},
		DedupeKey: runKey(p.Conversation, r.ID)}
	if !waiting {
		n.Kind, n.Ref.Result = notifications.KindConversationFinished, noticeResult(r.result)
	}
	return n
}

func noticeResult(r TurnResult) string {
	switch r {
	case TurnOK:
		return notifications.ResultFinished
	case TurnStopped:
		return notifications.ResultStopped
	}
	return notifications.ResultFailed
}

func (s *Service) closeAnswered(ctx context.Context, c watchedChat, found agentrt.Runs, run agentrt.SettledRun) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		after, err := answersFrom(ctx, tx, c.Conversation, run)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil || !ownerWroteAfter(found, c.User, after) {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_run_notices SET closed_at = ? WHERE conversation_id = ? AND run_id = ?`,
			s.now().UnixMilli(), c.Conversation, run.ID); err != nil {
			return err
		}
		return notifications.ReadTurnNotice(ctx, tx, c.User, runKey(c.Conversation, run.ID))
	})
}

func (s *Service) TurnStands(ctx context.Context, q access.Querier, user int64, ref notifications.Ref) (bool, error) {
	_, agent, err := s.PermissionOwner(ctx, q, user, ref.Conversation)
	if errors.Is(err, sql.ErrNoRows) || err == nil && agent != ref.ConversationRuntime {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ended int64
	err = q.QueryRowContext(ctx, `SELECT ended_at FROM conversation_run_notices WHERE conversation_id = ? AND run_id = ? AND closed_at IS NULL`,
		ref.Conversation, ref.Run).Scan(&ended)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	seen, err := seenSince(ctx, q, ref.Conversation, ended)
	return !seen, err
}

func (s *Service) TurnStandsNow(ctx context.Context, user int64, ref notifications.Ref) (bool, error) {
	if stands, err := s.TurnStands(ctx, s.db, user, ref); err != nil || !stands {
		return false, err
	}
	if open, err := s.unanswered(ctx, user, ref.Conversation, ref.ConversationRuntime, ref.Run); err != nil || !open {
		return false, err
	}
	return s.TurnStands(ctx, s.db, user, ref)
}

func (s *Service) unanswered(ctx context.Context, user, conversation, agent, run int64) (bool, error) {
	found, err := s.runsAfter(ctx, agent, run-1, 0)
	if errors.Is(err, ErrGone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	at := slices.IndexFunc(found.Runs, func(r agentrt.SettledRun) bool { return r.ID == run })
	if at < 0 {
		return false, nil
	}
	after, err := answersFrom(ctx, s.db, conversation, found.Runs[at])
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && !ownerWroteAfter(found, user, after), err
}
