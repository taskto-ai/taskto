package integrations

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
)

const maxIMAPPollMessages = 20

var errMessageTargetLost = errors.New("no approved message target")

type transactionalMessageTargets interface {
	MessageTargetsTx(context.Context, *sql.Tx, int64, int64) ([]inbound.Target, error)
}

type mailboxPoll interface {
	info() imapMailbox
	discover(uint32, time.Time) (imapDiscovery, error)
	arrivedSince([]uint32, time.Time) ([]uint32, error)
	fetch(uint32, time.Time) (inbound.Message, error)
	close()
}

func (s *imapPollSession) info() imapMailbox { return s.mailbox }

func readingStart(targets []inbound.Target, mailboxSince time.Time) (time.Time, error) {
	if len(targets) == 0 {
		return time.Time{}, errMessageTargetLost
	}
	first := targets[0].ApprovedSince
	for _, target := range targets[1:] {
		if target.ApprovedSince.Before(first) {
			first = target.ApprovedSince
		}
	}
	if first.IsZero() {
		return time.Time{}, errCursorInvalid
	}
	if mailboxSince.After(first) {
		return mailboxSince, nil
	}
	return first, nil
}

func (c imapCursor) searchSince() (time.Time, error) {
	var since time.Time
	if !c.StartAt.IsZero() {
		since = c.StartAt.UTC().AddDate(0, 0, -1)
	}
	if c.RescanSince == "" {
		return since, nil
	}
	rescan, err := time.Parse("2006-01-02", c.RescanSince)
	if err != nil {
		return time.Time{}, errCursorInvalid
	}
	if rescan.After(since) {
		return rescan, nil
	}
	return since, nil
}

func (s *Service) PollMessageMailbox(ctx context.Context, workspace, integration int64) error {
	client := &imapCheckClient{dialer: egress.Dialer{Policy: s.egress}}
	return s.pollMailboxWith(ctx, workspace, integration, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		return client.openPoll(ctx, c.Settings["host"], c.Settings["port"], c.Settings["username"], c.Extra["password"].Reveal(), c.Settings["folder"])
	})
}

func (s *Service) pollMailboxWith(ctx context.Context, workspace, integration int64, open func(context.Context, Credentials) (mailboxPoll, error)) error {
	targets := s.messages.Load().targets
	checked, ok := targets.(transactionalMessageTargets)
	if !ok {
		return errMessageTargetLost
	}
	available, err := targets.MessageTargets(ctx, workspace, integration)
	if err != nil {
		return err
	}
	if len(available) == 0 {
		return errMessageTargetLost
	}
	snapshot, err := s.store.imapSnapshot(ctx, workspace, integration)
	if err != nil {
		return err
	}
	start, err := readingStart(available, snapshot.Since)
	if err != nil {
		return err
	}
	box, err := open(ctx, snapshot.Credentials)
	if err != nil {
		return err
	}
	defer box.close()
	info := box.info()
	if info.UIDValidity == 0 || info.UIDNext == 0 {
		return errCursorInvalid
	}
	commit := func(expected *imapCursor, next imapCursor, messages []inbound.Message) error {
		err := s.store.tx(ctx, func(tx *sql.Tx) error {
			current, err := checked.MessageTargetsTx(ctx, tx, workspace, integration)
			if err != nil {
				return err
			}
			now, err := readingStart(current, snapshot.Since)
			if err != nil {
				return err
			}
			if !now.Equal(start) {
				return errMessageTargetLost
			}
			if err := s.store.saveIMAPCursorTx(ctx, tx, workspace, integration, snapshot.Revision, expected, next); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM integration_mailbox_refusals WHERE integration_id = ?`, integration); err != nil {
				return err
			}
			if len(messages) == 0 {
				return nil
			}
			return s.store.recordMessagesTx(ctx, tx, integration, messages, SourcePoll, s.store.now())
		})
		if err == nil && len(messages) > 0 {
			s.pokeMessages()
		}
		return err
	}
	cursor := imapCursor{UIDValidity: info.UIDValidity, NextUID: 1, StartAt: start}
	if snapshot.Cursor != nil {
		cursor = *snapshot.Cursor
		if start.After(cursor.SavedAt) {
			cursor.StartAt = start
		}
		if cursor.UIDValidity != info.UIDValidity {
			cursor.UIDValidity, cursor.NextUID, cursor.StartAt = info.UIDValidity, 1, start
			cursor.RescanSince = s.now().UTC().Add(-24 * time.Hour).Format("2006-01-02")
		}
	}
	since, err := cursor.searchSince()
	if err != nil {
		return err
	}
	found, err := box.discover(cursor.NextUID, since)
	if err != nil {
		return err
	}
	if !cursor.StartAt.IsZero() {
		if found.UIDs, err = box.arrivedSince(found.UIDs, cursor.StartAt); err != nil {
			return err
		}
	}
	next := found.Next
	if len(found.UIDs) > maxIMAPPollMessages {
		found.UIDs = found.UIDs[:maxIMAPPollMessages]
		next = found.UIDs[len(found.UIDs)-1] + 1
	}
	messages := make([]inbound.Message, 0, len(found.UIDs))
	var rejected []uint32
	for _, uid := range found.UIDs {
		msg, err := box.fetch(uid, s.now())
		if errors.Is(err, errIMAPMessageRejected) {
			rejected = append(rejected, uid)
			continue
		}
		if err != nil {
			return err
		}
		if err := msg.Check(); err != nil {
			return err
		}
		messages = append(messages, msg)
	}
	cursor.NextUID = next
	if next >= info.UIDNext {
		cursor.RescanSince, cursor.StartAt = "", time.Time{}
	}
	if err := commit(snapshot.Cursor, cursor, messages); err != nil {
		return err
	}
	for _, uid := range rejected {
		slog.WarnContext(ctx, "imap message rejected", "integration", integration, "uidvalidity", info.UIDValidity, "uid", uid)
	}
	return nil
}
