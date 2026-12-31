package conversations

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/schedule"
)

const KindReminder schedule.Kind = "conversation.reminder"

var errNoScheduler = errors.New("the scheduler is off")

type Reminder struct {
	At string `json:"at"`
}

func (s *Service) handleReminder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	if s.sched == nil {
		notReady(w, r, "a reminder needs the scheduler", errNoScheduler, "conversation", c.ID)
		return
	}
	user, workspace := caller(r)
	var req Reminder
	if r.Method == http.MethodPut {
		if !apierr.ReadJSON(w, r, &req, 1024) {
			return
		}
		if req.At == "" {
			apierr.Write(w, 400, apierr.CodeBadRequest, "a reminder needs a time")
			return
		}
	}
	var result Reminder
	var err error
	if r.Method == http.MethodGet {
		var job schedule.Job
		job, err = s.sched.Find(r.Context(), s.db, user, KindReminder, strconv.FormatInt(c.ID, 10))
		if errors.Is(err, schedule.ErrNotFound) {
			err = nil
		} else if err == nil && job.WorkspaceID == workspace && (job.State == schedule.StatePending || job.State == schedule.StateRunning) {
			result.At = job.RunAt.UTC().Format(time.RFC3339Nano)
		}
	} else {
		result, err = s.changeReminder(r.Context(), workspace, user, c.ID, req.At, false)
	}
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, ErrInactive):
		apierr.Write(w, 404, apierr.CodeConversationNotFound, errNotFound.Error())
	case errors.Is(err, schedule.ErrInvalid):
		apierr.Write(w, 400, apierr.CodeBadRequest, "choose a future time with a UTC offset")
	case errors.Is(err, schedule.ErrTooMany):
		apierr.Write(w, 429, apierr.CodeConversationReminderLimit, "too many scheduled jobs")
	case err != nil:
		serverError(w, r, err)
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, 200, result)
	}
}

func (s *Service) RemindOwner(ctx context.Context, workspace, user, conversation int64, at string) (Reminder, error) {
	if at == "" || s.sched == nil {
		return Reminder{}, schedule.ErrInvalid
	}
	return s.changeReminder(ctx, workspace, user, conversation, at, true)
}

func (s *Service) changeReminder(ctx context.Context, workspace, user, conversation int64, at string, viaTool bool) (Reminder, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Reminder{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if viaTool {
		p, err := PrincipalOf(ctx, tx, conversation)
		if err != nil {
			return Reminder{}, err
		}
		if p.User != user || p.Workspace != workspace {
			return Reminder{}, ErrInactive
		}
	}
	if _, err := reachIn(ctx, tx, workspace, user, conversation); err != nil {
		return Reminder{}, err
	}
	key := strconv.FormatInt(conversation, 10)
	var result Reminder
	if at == "" {
		_, err = s.sched.Cancel(ctx, tx, user, KindReminder, key)
	} else {
		due, parseErr := time.Parse(time.RFC3339Nano, at)
		due = due.UTC().Truncate(time.Millisecond)
		if parseErr != nil || !due.After(s.sched.Now()) {
			return Reminder{}, schedule.ErrInvalid
		}
		_, err = s.sched.Reschedule(ctx, tx, schedule.Job{Kind: KindReminder, WorkspaceID: workspace, UserID: user, DedupeKey: key, RunAt: due})
		result.At = due.Format(time.RFC3339Nano)
	}
	if err != nil {
		return Reminder{}, err
	}
	if err := tx.Commit(); err != nil {
		return Reminder{}, err
	}
	s.sched.Wake()
	return result, nil
}

func (s *Service) remind(ctx context.Context, job schedule.Job) error {
	id, err := strconv.ParseInt(job.DedupeKey, 10, 64)
	if err != nil {
		return schedule.Permanent(schedule.ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.sched.Claim(ctx, tx, job); err != nil {
		return err
	}
	c, err := reachIn(ctx, tx, job.WorkspaceID, job.UserID, id)
	if errors.Is(err, errNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := notifications.Add(ctx, tx, notifications.Notice{UserID: job.UserID, WorkspaceID: job.WorkspaceID, Kind: notifications.KindConversationReminder, Ref: notifications.Ref{Conversation: id, ConversationRuntime: c.agentID}, DedupeKey: job.Occurrence()}); err != nil {
		return err
	}
	return tx.Commit()
}
