package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/recordstore"
)

func (s *Service) EffectNotice(ctx context.Context, c *access.Checker, userID, workspaceID int64, ref notifications.Ref) (notifications.EffectNotice, error) {
	var out notifications.EffectNotice
	err := c.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		sp, err := snap.Check(ctx, userID, ref.Space)
		if errors.Is(err, access.ErrNotFound) || err == nil && (sp.WorkspaceID != workspaceID || sp.ArchivedAt != nil) {
			return nil
		}
		if err != nil {
			return err
		}
		acc, err := snap.App(ctx, userID, sp.ID, ref.App)
		if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrAppNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !acc.View || acc.ReadRecords == access.ScopeNone {
			return nil
		}
		a, err := app(ctx, tx, sp.ID, ref.App)
		if errors.Is(err, ErrNotFound) || err == nil && (a.ArchivedAt != nil || a.liveDef == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		var raw, kind string
		var id int64
		var creator sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT r.id, r.data, r.created_by, e.kind FROM app_effects e JOIN records r ON r.id = e.record_id `+recordstore.AppCollectionJoin+` AND c.app_id = e.app_id WHERE e.id = ? AND e.app_id = ? AND r.deleted_at IS NULL`, ref.Effect, ref.App).Scan(&id, &raw, &creator, &kind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !readable(acc, userID).Sees(creator) {
			return nil
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return err
		}
		label := firstFieldLabel(a.liveDef.Collection, data)
		out = notifications.EffectNotice{Record: label.Value, RecordType: label.Type, RecordID: id, Kind: kind}
		return nil
	})
	return out, err
}

type RecordLabel struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func firstFieldLabel(col Collection, data map[string]any) RecordLabel {
	if len(col.Fields) == 0 {
		return RecordLabel{}
	}
	f := col.Fields[0]
	switch f.Type {
	case TypeString, TypeTime, TypeBarcode, TypeDate:
		if v, ok := data[f.Name].(string); ok && v != "" {
			return RecordLabel{Type: f.Type, Value: v}
		}
	case TypeChoice:
		if v, ok := data[f.Name].(string); ok && v != "" {
			return RecordLabel{Type: TypeString, Value: f.label(v)}
		}
	case TypeNumber:
		if v, ok := data[f.Name].(float64); ok {
			return RecordLabel{Type: TypeNumber, Value: strconv.FormatFloat(v, 'f', -1, 64)}
		}
	}
	return RecordLabel{}
}
