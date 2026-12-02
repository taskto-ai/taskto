package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
)

// messageGrant is an internal prerequisite for dispatch. The caller must still
// reserve the effect in the durable send ledger before any external request.
type messageGrant struct {
	Slot, ToField, ChannelField, TextField, SentAtField string
}

func (s *Service) messageSnapshot(ctx context.Context, e effectRow, spec messageGrant) (msgsend.Request, error) {
	var req msgsend.Request
	err := s.access.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		var spaceID, workspaceID int64
		err := tx.QueryRowContext(ctx, `SELECT a.space_id, sp.workspace_id FROM apps a JOIN spaces sp ON sp.id = a.space_id WHERE a.id = ?`, e.appID).Scan(&spaceID, &workspaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse(apierr.CodeAppEffectAppAccess)
		}
		if err != nil {
			return err
		}
		if e.payload.SpaceID != spaceID {
			return refuse(apierr.CodeAppEffectSpaceChanged)
		}
		if err := s.authorizeAppOn(ctx, tx, snap, e, spaceID); err != nil {
			return err
		}
		b, err := liveBinding(ctx, tx, e.appID, spec.Slot)
		if errors.Is(err, ErrOffline) {
			return refuse(apierr.CodeAppEffectAppOffline)
		}
		if errors.Is(err, ErrNotFound) {
			return refuse(apierr.CodeAppEffectAppAccess)
		}
		if errors.Is(err, ErrIntegrationUnapproved) || errors.Is(err, ErrNotPublished) {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		if err != nil {
			return err
		}
		if b.Kind != KindMessages {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		ap, err := launchable(ctx, tx, spaceID, e.appID)
		if errors.Is(err, ErrOffline) {
			return refuse(apierr.CodeAppEffectAppOffline)
		}
		if errors.Is(err, ErrNotFound) {
			return refuse(apierr.CodeAppEffectAppAccess)
		}
		if err != nil {
			return err
		}
		if ap.liveDef == nil {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		var raw string
		err = tx.QueryRowContext(ctx, `SELECT data FROM app_rows WHERE id = ? AND app_id = ? AND deleted_at IS NULL`, e.recordID, e.appID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse(apierr.CodeAppEffectRecordGone)
		}
		if err != nil {
			return err
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return err
		}
		idx := slices.IndexFunc(b.Contract.Messages, func(m ContractMessage) bool {
			return m.Action == e.action && m.ActionKind == e.actionKind && m.ToField == spec.ToField && m.ChannelField == spec.ChannelField && m.TextField == spec.TextField && m.SentAtField == spec.SentAtField
		})
		if idx < 0 {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		m := b.Contract.Messages[idx]
		if m.When != nil && !ap.liveDef.Collection.holds(*m.When, data) {
			return refuse(apierr.CodeIntegrationConditionChanged)
		}
		to, okTo := data[spec.ToField].(string)
		channel, okChannel := data[spec.ChannelField].(string)
		text, okText := data[spec.TextField].(string)
		if !okTo || !okChannel || !okText || text == "" || utf8.RuneCountInString(text) > m.MaxLength {
			return refuse(apierr.CodeIntegrationMessageRefused)
		}
		to, channel, err = replyReceipt(ctx, tx, e.appID, b.IntegrationID, e.recordID, to, channel)
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errReplyReceipt) {
			return refuse(apierr.CodeIntegrationMessageRefused)
		}
		if err != nil {
			return err
		}
		req = msgsend.Request{WorkspaceID: workspaceID, IntegrationID: b.IntegrationID, SpaceID: spaceID, AppID: e.appID, RecordID: e.recordID, EffectID: e.id, Slot: spec.Slot, Channel: channel, To: to, Text: text}
		return nil
	})
	return req, err
}
