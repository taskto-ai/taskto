package apps

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/quota"
)

func (s *Service) completeMessage(ctx context.Context, e effectRow) error {
	if e.payload.Message == nil {
		return refuse(apierr.CodeIntegrationUnavailable)
	}
	pin := e.payload.Message
	err := s.write(ctx, func(tx *sql.Tx) error {
		var id int64
		var completed int
		var ended string
		err := tx.QueryRowContext(ctx, `SELECT id, ended_at, completed FROM integration_sends WHERE effect_id = ? AND integration_id = ? AND app_id = ? AND record_id = ? AND state = 'sent'`, e.id, pin.IntegrationID, e.appID, e.recordID).Scan(&id, &ended, &completed)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse(apierr.CodeIntegrationUnavailable)
		}
		if err != nil {
			return err
		}
		if completed != 0 {
			return nil
		}
		finish := func(field string) error {
			_, err := tx.ExecContext(ctx, `UPDATE integration_sends SET completed = 1, completed_field = NULLIF(?, '') WHERE id = ?`, field, id)
			return err
		}
		if _, _, err := s.messageSnapshotOn(ctx, s.access.On(tx), e, pin.Grant, false); err != nil {
			return err
		}
		if pin.Grant.SentAtField == "" {
			return finish("")
		}
		var newer int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM integration_sends WHERE app_id = ? AND record_id = ? AND state = 'sent' AND completed_field = ? AND (ended_at > ? OR (ended_at = ? AND id > ?)))`, e.appID, e.recordID, pin.Grant.SentAtField, ended, ended, id).Scan(&newer); err != nil {
			return err
		}
		if newer != 0 {
			return finish("")
		}
		stamp, err := time.Parse(time.RFC3339Nano, ended)
		if err != nil {
			return err
		}
		w := SystemWrite{Actor: SystemActor{Kind: SystemKindIntegration, ID: pin.IntegrationID}, SpaceID: e.payload.SpaceID, AppID: e.appID, RecordID: e.recordID, Action: "message.sent"}
		_, err = s.systemWriteTx(ctx, tx, w, func(def Definition, _ map[string]any) (systemDecision, error) {
			field, ok := def.Collection.field(pin.Grant.SentAtField)
			if !ok || timestampFits(field) != "" {
				return systemDecision{}, refuse(apierr.CodeIntegrationUnavailable)
			}
			value := stamp.UTC().Format(time.RFC3339Nano)
			if field.Type == TypeDate {
				value = stamp.UTC().Format(time.DateOnly)
			}
			return systemDecision{set: map[string]any{pin.Grant.SentAtField: value}, declared: []string{pin.Grant.SentAtField}}, nil
		})
		if err != nil {
			return err
		}
		return finish(pin.Grant.SentAtField)
	})
	if errors.Is(err, quota.ErrExceeded) {
		return refuse(apierr.CodeAppEffectQuota)
	}
	return err
}
