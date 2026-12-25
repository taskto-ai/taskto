package integrations

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const (
	messagePollInterval = 2 * time.Minute
	messagePollMaxWait  = time.Hour
	messagePollTick     = 5 * time.Second
)

type messagePollState struct {
	next               time.Time
	failures           int
	credentialsRefused bool
}

type messagePollTarget struct{ id, workspace, revision int64 }

func (s *Service) StartMessagePolling(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(messagePollTick)
		defer ticker.Stop()
		state := make(map[int64]messagePollState)
		for {
			s.messagePollPass(ctx, state, s.PollMessageMailbox)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (s *Service) messagePollPass(ctx context.Context, state map[int64]messagePollState, poll func(context.Context, int64, int64) error) {
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, workspace_id, mailbox_revision FROM integrations WHERE provider = 'email_imap' AND disabled_at IS NULL ORDER BY id`)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("integrations: couldn't list mailboxes for polling", "err", err)
		}
		return
	}
	var targets []messagePollTarget
	for rows.Next() {
		var target messagePollTarget
		if err := rows.Scan(&target.id, &target.workspace, &target.revision); err != nil {
			_ = rows.Close()
			return
		}
		targets = append(targets, target)
	}
	if errors.Join(rows.Err(), rows.Close()) != nil {
		return
	}
	active := make(map[int64]bool, len(targets))
	for _, target := range targets {
		active[target.id] = true
	}
	for id := range state {
		if !active[id] {
			delete(state, id)
		}
	}
	for _, target := range targets {
		if ctx.Err() != nil {
			return
		}
		previous := state[target.id]
		if s.now().Before(previous.next) {
			continue
		}
		err := poll(ctx, target.workspace, target.id)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errIMAPCredentialsRefused) {
			if noticeErr := s.store.recordMailboxRefusal(ctx, target.workspace, target.id, target.revision); noticeErr != nil {
				slog.Warn("integrations: mailbox notice failed")
			}
		}
		next := messagePollState{}
		if err != nil && !errors.Is(err, errMessageTargetLost) {
			next.failures = min(previous.failures+1, 6)
			next.credentialsRefused = errors.Is(err, errIMAPCredentialsRefused)
			slog.Warn("integrations: mailbox polling failed", "integration", target.id, "credentials_refused", next.credentialsRefused)
		}
		wait := min(messagePollInterval<<max(next.failures-1, 0), messagePollMaxWait)
		if errors.Is(err, errMessageTargetLost) {
			wait = 0
		}
		next.next = s.now().Add(wait)
		state[target.id] = next
	}
}
