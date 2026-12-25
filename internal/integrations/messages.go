package integrations

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
)

const KindMessages = "messages"

const (
	maxMessagesPerDelivery     = 100
	maxMetaMessagesPerDelivery = 1000
	messageBatch               = 100
)

type MessageReceiver interface {
	Verifier
	NormalizeMessages(body []byte) ([]inbound.Message, bool)
}

type messageSink struct {
	writer  inbound.Writer
	targets inbound.Targets
}

type storedMessage struct {
	id          int64
	integration int64
	workspace   int64
	attempts    int
	lease       int64
	received    time.Time
	msg         inbound.Message
}

var errMessageLeaseLost = errors.New("the message is no longer held by this try")

type noTargets struct{}

func (noTargets) MessageTargets(context.Context, int64, int64) ([]inbound.Target, error) {
	return nil, nil
}

func newMessageSink() *messageSink { return &messageSink{targets: noTargets{}} }

func (s *Service) UseMessages(w inbound.Writer, t inbound.Targets) {
	s.messages.Store(&messageSink{writer: w, targets: t})
}

func (s *Service) pokeMessages() {
	select {
	case s.messageWake <- struct{}{}:
	default:
	}
}

func (s *Store) recordMessages(ctx context.Context, integration int64, guard *hookGuard, msgs []inbound.Message, source string) error {
	at := s.now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := guard.check(ctx, s, tx, integration); err != nil {
			return err
		}
		return s.recordMessagesTx(ctx, tx, integration, msgs, source, at)
	})
}

func (s *Store) recordMessagesTx(ctx context.Context, tx *sql.Tx, integration int64, msgs []inbound.Message, source string, at time.Time) error {
	for _, m := range msgs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO integration_messages
			(integration_id, provider_message_id, source, channel, thread_key, from_address, from_name, subject, body, attachments,
			 occurred_at, arrived_at, covered_approval, newest_approval, received_at, next_attempt_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (integration_id, provider_message_id) DO NOTHING`,
			integration, m.ProviderID, source, m.Channel, m.ThreadKey, m.FromAddress, nullString(m.FromName), nullString(m.Subject),
			nullString(m.Body), m.Attachments, s.stamp(m.OccurredAt), s.optionalStamp(m.ArrivedAt),
			nullNumber(m.CoveredApproval, m.NewestApproval), nullNumber(m.NewestApproval, m.NewestApproval), s.stamp(at), s.stamp(at)); err != nil {
			return err
		}
	}
	return s.touchEvent(ctx, tx, integration, at)
}

func nullNumber(n, newest int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: newest > 0} }

func (s *Service) acceptMessages(w http.ResponseWriter, r *http.Request, integration int64, guard *hookGuard, p MessageReceiver, body []byte) {
	ctx := r.Context()
	msgs, ok := p.NormalizeMessages(body)
	limit := maxMessagesPerDelivery
	if _, isMeta := p.(metaReceiver); isMeta {
		limit = maxMetaMessagesPerDelivery
	}
	if ok && len(msgs) > limit {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeWebhookTooLarge, "the delivery has too many messages")
		return
	}
	valid := make([]inbound.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Check() == nil {
			valid = append(valid, m)
		}
	}
	if skipped := len(msgs) - len(valid); skipped > 0 {
		slog.WarnContext(ctx, "integrations: messages of a delivery were not stored", "integration", integration, "skipped", skipped)
	}
	if !ok || len(valid) == 0 {
		if err := s.store.noteEvent(ctx, integration, guard); err != nil {
			s.hookWriteFailed(w, r, err)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := s.store.recordMessages(ctx, integration, guard, valid, SourceWebhook); err != nil {
		s.hookWriteFailed(w, r, err)
		return
	}
	s.pokeMessages()
	w.WriteHeader(http.StatusOK)
}

func (s *Service) StartMessages(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		poll := time.NewTicker(eventPoll)
		defer poll.Stop()
		tidy := time.NewTicker(time.Hour)
		defer tidy.Stop()
		tidyC := tidy.C
		if s.messageTidy != nil {
			tidyC = s.messageTidy
		}
		for {
			s.drainMessages(ctx)
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
			case <-s.messageWake:
			case <-tidyC:
				if err := s.purgeMessages(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("integrations: purging old messages failed", "err", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s *Service) drainMessages(ctx context.Context) {
	for taken := 0; ctx.Err() == nil; taken++ {
		if taken == messageBatch {
			s.pokeMessages()
			return
		}
		ok, err := s.runMessage(ctx, s.messages.Load())
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("integrations: message worker", "err", err)
			}
			return
		}
		if !ok {
			return
		}
	}
}

func (s *Service) purgeMessages(ctx context.Context) error {
	t := s.now()
	done, all := s.store.stamp(t.Add(-keepEventsDone)), s.store.stamp(t.Add(-keepEventsAll))
	_, err := s.store.db.ExecContext(ctx, `DELETE FROM integration_messages
		WHERE (state IN ('applied', 'ignored') AND received_at < ?)
			OR (state IN ('failed', 'pending', 'running') AND received_at < ?)`,
		done, all)
	return err
}

func (s *Service) claimMessage(ctx context.Context) (m storedMessage, found bool, err error) {
	err = s.store.tx(ctx, func(tx *sql.Tx) error {
		t := s.now()
		at := s.store.stamp(t)
		for {
			var id int64
			var attempts int
			err := tx.QueryRowContext(ctx, `SELECT m.id, m.attempts FROM integration_messages m
				JOIN integrations i ON i.id = m.integration_id
				WHERE i.disabled_at IS NULL AND ((m.state = 'pending' AND m.next_attempt_at <= ?) OR (m.state = 'running' AND m.lease_until <= ?))
				ORDER BY m.id LIMIT 1`, at, at).Scan(&id, &attempts)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if attempts >= maxEventAttempts {
				if _, err := tx.ExecContext(ctx, `UPDATE integration_messages `+endMessageSet+` WHERE id = ?`,
					EventFailed, string(apierr.CodeIntegrationEventGaveUp), at, id); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE integration_messages
				SET state = 'running', attempts = attempts + 1, lease = lease + 1, lease_until = ? WHERE id = ?`,
				s.store.stamp(t.Add(eventLease)), id); err != nil {
				return err
			}
			var occurred, arrived, received string
			err = tx.QueryRowContext(ctx, `SELECT m.id, m.integration_id, i.workspace_id, m.attempts, m.lease, m.provider_message_id, m.channel,
					m.thread_key, coalesce(m.from_address, ''), coalesce(m.from_name, ''), coalesce(m.subject, ''), coalesce(m.body, ''),
					m.attachments, m.occurred_at, coalesce(m.arrived_at, ''),
					coalesce(m.covered_approval, 0), coalesce(m.newest_approval, 0), m.received_at
				FROM integration_messages m JOIN integrations i ON i.id = m.integration_id WHERE m.id = ?`, id).
				Scan(&m.id, &m.integration, &m.workspace, &m.attempts, &m.lease, &m.msg.ProviderID, &m.msg.Channel, &m.msg.ThreadKey,
					&m.msg.FromAddress, &m.msg.FromName, &m.msg.Subject, &m.msg.Body, &m.msg.Attachments, &occurred, &arrived,
					&m.msg.CoveredApproval, &m.msg.NewestApproval, &received)
			if err != nil {
				return err
			}
			if m.msg.OccurredAt, err = time.Parse(timeFormat, occurred); err != nil {
				return err
			}
			if m.msg.ArrivedAt, err = optionalTime(arrived); err != nil {
				return err
			}
			if m.received, err = time.Parse(timeFormat, received); err != nil {
				return err
			}
			found = true
			return nil
		}
	})
	return m, found, err
}

func (s *Service) runMessage(ctx context.Context, sink *messageSink) (bool, error) {
	m, found, err := s.claimMessage(ctx)
	if err != nil || !found {
		return false, err
	}
	try, cancel := context.WithTimeout(ctx, eventTimeout)
	defer cancel()
	settled, err := s.deliverMessage(try, sink, m)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return true, s.settleMessage(ctx, m, settled, err)
}

func (s *Service) deliverMessage(ctx context.Context, sink *messageSink, m storedMessage) (settled bool, err error) {
	targets, err := sink.targets.MessageTargets(ctx, m.workspace, m.integration)
	if err != nil {
		return false, err
	}
	targets = slices.DeleteFunc(targets, func(t inbound.Target) bool { return !t.Gets(m.msg) })
	wrote, refused := false, false
	failed := ""
	for i, target := range targets {
		w := inbound.Write{
			WorkspaceID: m.workspace, IntegrationID: m.integration, AppID: target.AppID, Slot: target.Slot,
			MessageID: m.id, Message: m.msg, ReceivedAt: m.received,
		}
		last := i == len(targets)-1
		w.Done = func(ctx context.Context, tx *sql.Tx, _ inbound.Result) error {
			var held bool
			var err error
			if last && failed == "" {
				held, err = s.store.endMessage(ctx, tx, m.id, m.lease, EventApplied, "", s.store.stamp(s.now()))
			} else {
				held, err = s.store.holdMessage(ctx, tx, m.id, m.lease)
			}
			if err != nil {
				return err
			}
			if !held {
				return errMessageLeaseLost
			}
			settled = last && failed == ""
			return nil
		}
		res, err := sink.writer.WriteMessage(ctx, w)
		var term *inbound.Terminal
		switch {
		case errors.Is(err, inbound.ErrRefused):
			refused = true
		case errors.As(err, &term) && term.Code != "":
			failed = term.Code
		case err != nil:
			return false, err
		case res.Written:
			wrote = true
		}
	}
	if failed != "" {
		return false, Fail(apierr.Code(failed))
	}
	switch {
	case wrote || settled:
		return settled, nil
	case refused:
		return false, Ignore(apierr.CodeIntegrationMessageRefused)
	}
	return false, Ignore(apierr.CodeIntegrationMessageNoApp)
}

func (s *Service) settleMessage(ctx context.Context, m storedMessage, settled bool, cause error) error {
	t := s.now()
	at := s.store.stamp(t)
	var ee *EventError
	switch {
	case cause == nil && settled:
		return nil
	case cause == nil:
		return s.finishMessage(ctx, m, EventApplied, "", at)
	case errors.As(cause, &ee) && ee.ignored:
		return s.finishMessage(ctx, m, EventIgnored, ee.Code, at)
	case errors.As(cause, &ee) && ee.failed:
		return s.finishMessage(ctx, m, EventFailed, ee.Code, at)
	}
	slog.Warn("integrations: a message couldn't be handed to its apps", "message", m.id, "integration", m.integration, "attempt", m.attempts)
	if m.attempts >= maxEventAttempts {
		return s.finishMessage(ctx, m, EventFailed, apierr.CodeIntegrationEventGaveUp, at)
	}
	wait := min(eventBackoffBase<<(m.attempts-1), eventBackoffMax)
	_, err := s.store.db.ExecContext(ctx, `UPDATE integration_messages
		SET state = 'pending', next_attempt_at = ?, lease_until = NULL, error_code = ?
		WHERE id = ? AND state = 'running' AND lease = ?`,
		s.store.stamp(t.Add(wait)), string(apierr.CodeIntegrationEventGaveUp), m.id, m.lease)
	return err
}

func (s *Service) finishMessage(ctx context.Context, m storedMessage, state string, code apierr.Code, at string) error {
	return s.store.tx(ctx, func(tx *sql.Tx) error {
		_, err := s.store.endMessage(ctx, tx, m.id, m.lease, state, code, at)
		return err
	})
}

func (s *Store) holdMessage(ctx context.Context, tx *sql.Tx, id, lease int64) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE integration_messages SET lease = lease WHERE id = ? AND state = 'running' AND lease = ?`, id, lease)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

const endMessageSet = `SET state = ?, error_code = ?, lease_until = NULL, processed_at = ?,
	from_address = NULL, from_name = NULL, subject = NULL, body = NULL`

func (s *Store) endMessage(ctx context.Context, tx *sql.Tx, id, lease int64, state string, code apierr.Code, at string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE integration_messages `+endMessageSet+`
		WHERE id = ? AND state = 'running' AND lease = ?`, state, nullString(string(code)), at, id, lease)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
