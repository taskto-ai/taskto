package apps

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/notifications"
)

func TestEffectNoticeChecksRecordAccessAtReadTime(t *testing.T) {
	f := newFX(t)
	f.mustSubmit(f.alice, "effect-notice-1", "East gate", "fail")
	var effect int64
	if err := f.e.db.QueryRow(`SELECT id FROM app_effects WHERE app_id = ? AND kind = 'create_document'`, f.app.ID).Scan(&effect); err != nil {
		t.Fatal(err)
	}
	ref := notifications.Ref{Space: f.shared.ID, App: f.app.ID, Effect: effect}
	got, err := f.e.s.EffectNotice(context.Background(), f.e.s.access, f.alice.id, f.ws, ref)
	if err != nil || got.Record != "East gate" || got.Kind != EffectCreateDocument || got.RecordID == 0 {
		t.Fatalf("notice = %+v, %v", got, err)
	}
	if _, err := f.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, f.shared.ID, f.alice.id); err != nil {
		t.Fatal(err)
	}
	got, err = f.e.s.EffectNotice(context.Background(), f.e.s.access, f.alice.id, f.ws, ref)
	if err != nil || got.RecordID != 0 || got.Record != "" {
		t.Fatalf("after access lost: %+v, %v", got, err)
	}
}
