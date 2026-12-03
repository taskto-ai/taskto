package apps

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
)

type messageGrant struct {
	Slot, ToField, ChannelField, TextField, SentAtField string
}

type messagePin struct {
	Grant         messageGrant `json:"grant"`
	ContractHash  string       `json:"contract_hash"`
	IntegrationID int64        `json:"integration_id"`
	EffectHash    string       `json:"effect_hash"`
	Text          *string      `json:"text,omitempty"`
}

func messageEffectHash(effect Effect) (string, error) {
	raw, err := json.Marshal(effect)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func queuedMessagePayload(ctx context.Context, tx *sql.Tx, appID int64, actionName, actionKind string, position int) (payload, error) {
	var p payload
	var release sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT space_id, live_release FROM apps WHERE id = ? AND archived_at IS NULL`, appID).Scan(&p.SpaceID, &release); err != nil {
		return p, err
	}
	if !release.Valid {
		return p, ErrNotPublished
	}
	rel, err := loadRelease(ctx, tx, appID, release.Int64, true)
	if err != nil {
		return p, err
	}
	action, ok := rel.Definition.Actions[actionName]
	if !ok || action.Kind != actionKind || position < 0 || position >= len(action.Effects) {
		return p, ErrIntegrationUnapproved
	}
	effect := action.Effects[position]
	if effect.Kind != EffectSendMessage {
		return p, ErrIntegrationUnapproved
	}
	b, err := liveBinding(ctx, tx, appID, effect.Integration)
	if err != nil {
		return p, err
	}
	if b.Kind != KindMessages || b.IntegrationID <= 0 || b.ContractHash == "" {
		return p, ErrIntegrationUnapproved
	}
	hash, err := messageEffectHash(effect)
	if err != nil {
		return p, err
	}
	p.Message = &messagePin{Grant: messageGrant{Slot: effect.Integration, ToField: effect.ToField, ChannelField: effect.ChannelField, TextField: effect.TextField, SentAtField: effect.SentAtField}, ContractHash: b.ContractHash, IntegrationID: b.IntegrationID, EffectHash: hash}
	return p, nil
}

func (s *Service) messageSnapshot(ctx context.Context, e effectRow, spec messageGrant) (msgsend.Request, error) {
	req, channelField, err := s.messageSnapshotOn(ctx, s.access, e, spec, true)
	if err != nil {
		return req, err
	}
	return req, s.checkApprovedChannel(ctx, req, channelField)
}

func (s *Service) checkApprovedChannel(ctx context.Context, req msgsend.Request, channelField Field) error {
	lister, ok := s.platform.Messages.(msgsend.ChannelLister)
	if !ok {
		return nil
	}
	channels, err := lister.ReplyChannels(ctx, req.WorkspaceID, req.IntegrationID, req.SpaceID)
	if err != nil {
		return err
	}
	if len(channels) < 2 {
		return nil
	}
	if channelField.Type == TypeChoice || req.Channel == channels[0] {
		return nil
	}
	return refuse(apierr.CodeIntegrationMessageRefused)
}

func (s *Service) messageSnapshotOn(ctx context.Context, checker *access.Checker, e effectRow, spec messageGrant, checkCondition bool) (msgsend.Request, Field, error) {
	var req msgsend.Request
	var channelField Field
	err := checker.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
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
		if off, err := snap.DisabledTx(ctx, tx, e.userID); err != nil {
			return err
		} else if off {
			return errHeld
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
		pin := e.payload.Message
		if pin == nil || pin.ContractHash == "" || pin.IntegrationID <= 0 || pin.EffectHash == "" ||
			b.Kind != KindMessages || b.ContractHash != pin.ContractHash || b.IntegrationID != pin.IntegrationID || pin.Grant != spec {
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
		hash, err := messageEffectHash(effect)
		if err != nil {
			return err
		}
		if hash != pin.EffectHash {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		if effect.Kind != EffectSendMessage || effect.Integration != spec.Slot || effect.ToField != spec.ToField ||
			effect.ChannelField != spec.ChannelField || effect.TextField != spec.TextField || effect.SentAtField != spec.SentAtField {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		channelField, _ = ap.liveDef.Collection.field(effect.ChannelField)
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
		if checkCondition && effect.When != nil && !ap.liveDef.Collection.holds(*effect.When, data) {
			return refuse(apierr.CodeIntegrationConditionChanged)
		}
		to, okTo := data[spec.ToField].(string)
		channel, okChannel := data[spec.ChannelField].(string)
		text, okText := data[spec.TextField].(string)
		if pin.Text != nil {
			text, okText = *pin.Text, true
		}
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
	return req, channelField, err
}
