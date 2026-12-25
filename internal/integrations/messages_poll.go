package integrations

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
)

const (
	maxIMAPPollMessages = 20
	firstIMAPDateBatch  = 4
)

var errMessageTargetLost = errors.New("no approved message target")

type transactionalMessageTargets interface {
	MessageTargetsTx(context.Context, *sql.Tx, int64, int64) ([]inbound.Target, error)
	StartFutureApprovalsTx(context.Context, *sql.Tx, int64, []inbound.Target, time.Time) error
}

type mailboxPoll interface {
	info() imapMailbox
	discover(uint32, time.Time) (imapDiscovery, error)
	arrivals([]uint32) (map[uint32]time.Time, error)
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

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func approvedAfter(targets []inbound.Target, at time.Time) bool {
	return slices.ContainsFunc(targets, func(t inbound.Target) bool { return t.ApprovedSince.After(at) })
}

func (c imapCursor) searchSince(start time.Time) (time.Time, error) {
	var since time.Time
	if start.After(c.CaughtUpAt) {
		since = start.UTC().AddDate(0, 0, -1)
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
	opened := s.now()
	box, err := open(ctx, snapshot.Credentials)
	if err != nil {
		return err
	}
	defer box.close()
	info := box.info()
	if info.UIDValidity == 0 || info.UIDNext == 0 {
		return errCursorInvalid
	}
	cursor := imapCursor{UIDValidity: info.UIDValidity, NextUID: 1}
	if snapshot.Cursor != nil {
		cursor = *snapshot.Cursor
		if cursor.UIDValidity != info.UIDValidity {
			cursor.UIDValidity, cursor.NextUID, cursor.CaughtUpAt = info.UIDValidity, 1, time.Time{}
			cursor.RescanSince = s.now().UTC().Add(-24 * time.Hour).Format("2006-01-02")
		}
	}
	caughtUpAt := cursor.CaughtUpAt
	dated := approvedAfter(available, caughtUpAt)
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
			if !now.Equal(start) || !dated && len(messages) > 0 && approvedAfter(current, caughtUpAt) {
				return errMessageTargetLost
			}
			if err := s.store.saveIMAPCursorTx(ctx, tx, workspace, integration, snapshot.Revision, expected, next); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM integration_mailbox_refusals WHERE integration_id = ?`, integration); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM integration_mailbox_stalls WHERE integration_id = ?`, integration); err != nil {
				return err
			}
			if len(messages) > 0 {
				if err := s.store.recordMessagesTx(ctx, tx, integration, messages, SourcePoll, s.store.now()); err != nil {
					return err
				}
			}
			if next.NextUID < info.UIDNext {
				return nil
			}
			return checked.StartFutureApprovalsTx(ctx, tx, integration, available, opened)
		})
		if err == nil && len(messages) > 0 {
			s.pokeMessages()
		}
		return err
	}
	since, err := cursor.searchSince(start)
	if err != nil {
		return err
	}
	found, err := box.discover(cursor.NextUID, since)
	if err != nil {
		return err
	}
	read := s.readFound(box, found, dated, start.Truncate(time.Second), caughtUpAt)
	if read.err != nil && read.next <= cursor.NextUID {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "imap poll can't get past a message", "integration", integration, "uidvalidity", info.UIDValidity, "uid", read.next)
			if err := s.store.recordMailboxStall(ctx, workspace, integration, snapshot.Revision, info.UIDValidity, read.next); err != nil {
				slog.WarnContext(ctx, "integrations: mailbox stall not recorded", "integration", integration)
			}
		}
		return read.err
	}
	cursor.NextUID = read.next
	if read.next >= info.UIDNext {
		cursor.RescanSince, cursor.CaughtUpAt = "", opened
	}
	if err := commit(snapshot.Cursor, cursor, read.messages); err != nil {
		return err
	}
	for _, uid := range read.rejected {
		slog.WarnContext(ctx, "imap message rejected", "integration", integration, "uidvalidity", info.UIDValidity, "uid", uid)
	}
	if read.err != nil {
		slog.WarnContext(ctx, "imap poll stopped part-way, the rest is read by the next one", "integration", integration, "uidvalidity", info.UIDValidity, "uid", read.next, "messages", len(read.messages))
	}
	return nil
}

type mailboxRead struct {
	messages []inbound.Message
	rejected []uint32
	next     uint32
	err      error
}

func (s *Service) readFound(box mailboxPoll, found imapDiscovery, dated bool, first, caughtUpAt time.Time) mailboxRead {
	read := mailboxRead{next: found.Next}
	stopped := func(uid uint32, err error) mailboxRead {
		read.next, read.err = uid, err
		return read
	}
	batch := firstIMAPDateBatch
	for rest := found.UIDs; len(rest) > 0; {
		part := rest
		arrived := map[uint32]time.Time{}
		if dated {
			part = rest[:min(batch, len(rest))]
			batch = min(2*batch, imapDateBatch)
			var err error
			if arrived, err = box.arrivals(part); err != nil {
				return stopped(part[0], err)
			}
		}
		rest = rest[len(part):]
		for _, uid := range part {
			at, ok := arrived[uid]
			if dated && (!ok || later(at, caughtUpAt).Before(first)) {
				continue
			}
			if len(read.messages)+len(read.rejected) == maxIMAPPollMessages {
				read.next = uid
				return read
			}
			msg, err := box.fetch(uid, s.now())
			if errors.Is(err, errIMAPMessageRejected) {
				read.rejected = append(read.rejected, uid)
				continue
			}
			if err == nil {
				err = msg.Check()
			}
			if err != nil {
				return stopped(uid, err)
			}
			msg.ArrivedAt = later(at, caughtUpAt)
			read.messages = append(read.messages, msg)
		}
	}
	return read
}
