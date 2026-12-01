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
	fetch(uint32, time.Time) (inbound.Message, error)
	close()
}

func (s *imapPollSession) info() imapMailbox { return s.mailbox }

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
			if len(current) == 0 {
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
	if snapshot.Cursor == nil {
		return commit(nil, imapCursor{UIDValidity: info.UIDValidity, NextUID: info.UIDNext}, nil)
	}
	cursor := *snapshot.Cursor
	if cursor.UIDValidity != info.UIDValidity {
		cursor.UIDValidity, cursor.NextUID = info.UIDValidity, 1
		cursor.RescanSince = s.now().UTC().Add(-24 * time.Hour).Format("2006-01-02")
	}
	var since time.Time
	if cursor.RescanSince != "" {
		since, err = time.Parse("2006-01-02", cursor.RescanSince)
		if err != nil {
			return errCursorInvalid
		}
	}
	found, err := box.discover(cursor.NextUID, since)
	if err != nil {
		return err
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
		cursor.RescanSince = ""
	}
	if err := commit(snapshot.Cursor, cursor, messages); err != nil {
		return err
	}
	for _, uid := range rejected {
		slog.WarnContext(ctx, "imap message rejected", "integration", integration, "uidvalidity", info.UIDValidity, "uid", uid)
	}
	return nil
}
