package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/quota"
)

var errNoMessageHandler = errors.New("the app declares no handler for this message")
var errChannelExcluded = errors.New("the message's channel is not one of the field's options")

func (s *Service) MessageTargets(ctx context.Context, workspaceID, integrationID int64) ([]inbound.Target, error) {
	var out []inbound.Target
	err := s.snapshot(ctx, func(q queryer) (err error) {
		out, err = messageTargets(ctx, q, workspaceID, integrationID)
		return err
	})
	return out, err
}

func (s *Service) MessageTargetsTx(ctx context.Context, tx *sql.Tx, workspaceID, integrationID int64) ([]inbound.Target, error) {
	return messageTargets(ctx, tx, workspaceID, integrationID)
}

func messageTargets(ctx context.Context, q queryer, workspaceID, integrationID int64) ([]inbound.Target, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT a.app_id, a.slot
		FROM app_integration_approvals a
		JOIN apps ap ON ap.id = a.app_id
		JOIN spaces sp ON sp.id = ap.space_id AND sp.workspace_id = ?
		JOIN integrations i ON i.id = a.integration_id AND i.workspace_id = sp.workspace_id
		WHERE a.integration_id = ? AND a.status = 'approved' AND a.kind = ?
		ORDER BY a.app_id, a.slot`, workspaceID, integrationID, KindMessages)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []inbound.Target
	for rows.Next() {
		var t inbound.Target
		if err := rows.Scan(&t.AppID, &t.Slot); err != nil {
			return nil, err
		}
		found = append(found, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []inbound.Target{}
	for _, t := range found {
		b, err := liveBinding(ctx, q, t.AppID, t.Slot)
		switch {
		case errors.Is(err, ErrNotFound), errors.Is(err, ErrOffline), errors.Is(err, ErrNotPublished), errors.Is(err, ErrIntegrationUnapproved):
			continue
		case err != nil:
			return nil, err
		case b.IntegrationID != integrationID || b.Kind != KindMessages:
			continue
		}
		if t, err = messageTarget(ctx, q, t.AppID, t.Slot, b); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

const approvalStart = `min(decided_at, coalesce(covers_since, decided_at))`

func messageTarget(ctx context.Context, q queryer, appID int64, slot string, live Binding) (inbound.Target, error) {
	t := inbound.Target{AppID: appID, Slot: slot}
	var since string
	err := q.QueryRowContext(ctx, `SELECT `+approvalStart+`, coalesce(mail_approval, i.mail_approvals)
		FROM app_integration_approvals JOIN integrations i ON i.id = integration_id
		WHERE app_id = ? AND slot = ? AND contract_hash = ? AND status = 'approved'`,
		appID, slot, live.ContractHash).Scan(&since, &t.Approval)
	if err != nil {
		return inbound.Target{}, err
	}
	t.ApprovedSince, err = time.Parse(timeFormat, since)
	return t, err
}

func numberMailApproval(ctx context.Context, tx *sql.Tx, integrationID, approval int64, at string) error {
	var number int64
	if err := tx.QueryRowContext(ctx, `UPDATE integrations SET mail_approvals = mail_approvals + 1,
			mailbox_since = CASE WHEN mailbox_since > ?1 THEN ?1 ELSE mailbox_since END
		WHERE id = ?2 RETURNING mail_approvals`, at, integrationID).Scan(&number); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE app_integration_approvals SET mail_approval = ? WHERE id = ?`, number, approval)
	return err
}

func (s *Service) StartFutureApprovalsTx(ctx context.Context, tx *sql.Tx, integrationID int64, read []inbound.Target, at time.Time) error {
	for _, t := range read {
		if !t.ApprovedSince.After(at) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE app_integration_approvals SET covers_since = ?
			WHERE integration_id = ? AND app_id = ? AND kind = ? AND status = 'approved' AND `+approvalStart+` = ?
				AND NOT EXISTS (SELECT 1 FROM integration_messages m
					WHERE m.integration_id = app_integration_approvals.integration_id AND m.state IN ('pending', 'running')
						AND coalesce(m.arrived_at >= ?, true))`,
			s.stamp(at), integrationID, t.AppID, KindMessages, s.stamp(t.ApprovedSince), s.stamp(at.Truncate(time.Second))); err != nil {
			return err
		}
	}
	return nil
}

func keepMessageStart(ctx context.Context, tx *sql.Tx, appID int64, replaced *Definition, live Definition) error {
	if replaced == nil {
		return nil
	}
	for _, before := range sortedKeys(replaced.Integrations) {
		was := replaced.contract(before)
		if was.Kind != KindMessages {
			continue
		}
		for _, slot := range sortedKeys(live.Integrations) {
			if _, err := tx.ExecContext(ctx, `
				UPDATE app_integration_approvals SET covers_since = min(earlier.since, `+approvalStart+`),
					mail_approval = min(earlier.number, mail_approval)
				FROM (SELECT integration_id AS integration, `+approvalStart+` AS since, mail_approval AS number FROM app_integration_approvals
					WHERE app_id = ?1 AND slot = ?2 AND contract_hash = ?3 AND status = 'approved') AS earlier
				WHERE app_id = ?1 AND slot = ?4 AND contract_hash = ?5 AND kind = ?6 AND status = 'approved'
					AND integration_id = earlier.integration
					AND (earlier.since < `+approvalStart+` OR earlier.number < mail_approval)`,
				appID, before, was.Hash(), slot, live.contract(slot).Hash(), KindMessages); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) WriteMessage(ctx context.Context, w inbound.Write) (inbound.Result, error) {
	if err := w.Message.Check(); err != nil {
		return inbound.Result{}, inbound.ErrRefused
	}
	var res inbound.Result
	var binding Binding
	err := s.write(ctx, func(tx *sql.Tx) error {
		var spaceID, workspaceID int64
		err := tx.QueryRowContext(ctx, `SELECT a.space_id, sp.workspace_id FROM apps a JOIN spaces sp ON sp.id = a.space_id WHERE a.id = ?`, w.AppID).
			Scan(&spaceID, &workspaceID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && workspaceID != w.WorkspaceID {
			return inbound.ErrRefused
		}
		if err != nil {
			return err
		}
		var existing int64
		err = tx.QueryRowContext(ctx, `SELECT row_id FROM app_message_receipts
			WHERE app_id = ? AND integration_id = ? AND provider_message_id = ?`,
			w.AppID, w.IntegrationID, w.Message.ProviderID).Scan(&existing)
		switch {
		case err == nil:
			res = inbound.Result{RecordID: existing, Written: false}
			return messageDone(ctx, tx, w, res)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		write := SystemInsertWrite{
			Actor: SystemActor{Kind: SystemKindIntegration, ID: w.IntegrationID}, SpaceID: spaceID, AppID: w.AppID,
			Action: EventMessageReceived,
			Guard: func(ctx context.Context, tx *sql.Tx) error {
				b, err := liveBinding(ctx, tx, w.AppID, w.Slot)
				if err != nil {
					return err
				}
				if b.IntegrationID != w.IntegrationID || b.Kind != KindMessages {
					return ErrIntegrationUnapproved
				}
				target, err := messageTarget(ctx, tx, w.AppID, w.Slot, b)
				if err != nil {
					return err
				}
				if !target.Gets(w.Message) {
					return ErrIntegrationUnapproved
				}
				binding = b
				return nil
			},
		}
		id, err := s.systemInsertTx(ctx, tx, write, func(def Definition) (map[string]any, []string, error) {
			return messageFields(def, binding, w)
		})
		if errors.Is(err, errNoMessageHandler) {
			res = inbound.Result{NoHandler: true}
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_message_receipts
			(app_id, integration_id, provider_message_id, row_id, channel, reply_to, subject)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			w.AppID, w.IntegrationID, w.Message.ProviderID, id, w.Message.Channel, w.Message.FromAddress, receiptSubject(w.Message)); err != nil {
			return err
		}
		res = inbound.Result{RecordID: id, Written: true}
		return messageDone(ctx, tx, w, res)
	})
	var se *settleError
	switch {
	case errors.Is(err, ErrFull), errors.Is(err, quota.ErrExceeded):
		if nerr := s.notifyMessage(ctx, w, "full"); nerr != nil {
			return inbound.Result{}, nerr
		}
		return inbound.Result{}, &inbound.Terminal{Code: string(apierr.CodeIntegrationMessageAppFull)}
	case errors.Is(err, errChannelExcluded):
		if nerr := s.notifyMessage(ctx, w, "channel"); nerr != nil {
			return inbound.Result{}, nerr
		}
		return inbound.Result{}, inbound.ErrRefused
	case errors.As(err, &se):
		return inbound.Result{}, se.err
	case errors.Is(err, inbound.ErrRefused), errors.Is(err, ErrNotFound), errors.Is(err, ErrOffline),
		errors.Is(err, ErrNotPublished), errors.Is(err, ErrIntegrationUnapproved), errors.Is(err, ErrReadOnly),
		errors.Is(err, ErrInvalid), errors.Is(err, ErrSystemField):
		return inbound.Result{}, inbound.ErrRefused
	case err != nil:
		return inbound.Result{}, err
	}
	return res, nil
}

func messageDone(ctx context.Context, tx *sql.Tx, w inbound.Write, res inbound.Result) error {
	if w.Done == nil {
		return nil
	}
	if err := w.Done(ctx, tx, res); err != nil {
		return &settleError{err}
	}
	return nil
}

func messageFields(def Definition, binding Binding, w inbound.Write) (map[string]any, []string, error) {
	i := slices.IndexFunc(binding.Contract.Handlers, func(h ContractHandler) bool { return h.Event == EventMessageReceived })
	if i < 0 {
		return nil, nil, errNoMessageHandler
	}
	set := map[string]any{}
	var declared []string
	for _, item := range binding.Contract.Handlers[i].Sets {
		declared = append(declared, item.Field)
		f, ok := def.Collection.field(item.Field)
		if !ok {
			return nil, nil, &systemFieldError{field: item.Field, why: "isn't in the app any more"}
		}
		v, ok, err := messageValue(f, item, w)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			set[item.Field] = v
		}
	}
	return set, declared, nil
}

func messageValue(f Field, set ContractSet, w inbound.Write) (any, bool, error) {
	if set.From == "" {
		var v any
		if err := json.Unmarshal(set.Value, &v); err != nil {
			return nil, false, err
		}
		return v, true, nil
	}
	m := w.Message
	switch set.From {
	case SourceChannel:
		if f.Type == TypeChoice && m.Channel != "" && !slices.Contains(f.Options, m.Channel) {
			return nil, false, errChannelExcluded
		}
		return m.Channel, m.Channel != "", nil
	case SourceFromAddress:
		return m.FromAddress, m.FromAddress != "", nil
	case SourceFromName:
		return m.FromName, m.FromName != "", nil
	case SourceSubject:
		return m.Subject, m.Subject != "", nil
	case SourceBody:
		return cutRunes(m.Body, f.MaxLength), true, nil
	case SourceThreadKey:
		return m.ThreadKey, m.ThreadKey != "", nil
	case SourceOccurredAt:
		return messageTime(f, m.OccurredAt), true, nil
	case SourceReceivedAt:
		return messageTime(f, w.ReceivedAt), true, nil
	case SourceAttachmentCount:
		return float64(m.Attachments), true, nil
	}
	return nil, false, nil
}

func messageTime(f Field, at time.Time) any {
	at = at.UTC()
	if f.Type == TypeDate {
		return at.Format(time.DateOnly)
	}
	return at.Format(time.RFC3339)
}

func cutRunes(s string, max int) string {
	if max < 1 || utf8.RuneCountInString(s) <= max {
		return s
	}
	i := 0
	for n := 0; n < max; n++ {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i]
}

func (s *Service) notifyMessage(ctx context.Context, w inbound.Write, why string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT user_id FROM memberships WHERE workspace_id = ? AND role = 'admin'`, w.WorkspaceID)
		if err != nil {
			return err
		}
		var admins []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			admins = append(admins, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		key := fmt.Sprintf("message:%s:%d:%d", why, w.MessageID, w.AppID)
		if w.MessageID == 0 {
			key = "message:" + why + ":" + w.Message.ProviderID + ":" + strconv.FormatInt(w.AppID, 10)
		}
		for _, id := range admins {
			if err := notifications.Add(ctx, tx, notifications.Notice{
				UserID: id, WorkspaceID: w.WorkspaceID, Kind: notifications.KindIntegrationEvent,
				Ref:       notifications.Ref{Integration: w.IntegrationID, Message: w.MessageID},
				DedupeKey: key,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
