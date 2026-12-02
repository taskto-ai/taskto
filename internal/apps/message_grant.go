package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
)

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
		action, ok := ap.liveDef.Actions[e.action]
		if !ok || action.Kind != e.actionKind || e.position < 0 || e.position >= len(action.Effects) {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		effect := action.Effects[e.position]
		if effect.Kind != EffectSendMessage || effect.Integration != spec.Slot || effect.ToField != spec.ToField ||
			effect.ChannelField != spec.ChannelField || effect.TextField != spec.TextField || effect.SentAtField != spec.SentAtField {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		field, ok := ap.liveDef.Collection.field(effect.TextField)
		if !ok || field.Type != TypeString || field.MaxLength < 1 || field.MaxLength > 4096 {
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
		if effect.When != nil && !ap.liveDef.Collection.holds(*effect.When, data) {
			return refuse(apierr.CodeIntegrationConditionChanged)
		}
		to, okTo := data[spec.ToField].(string)
		channel, okChannel := data[spec.ChannelField].(string)
		text, okText := data[spec.TextField].(string)
		if !okTo || !okChannel || !okText || text == "" || utf8.RuneCountInString(text) > field.MaxLength {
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
