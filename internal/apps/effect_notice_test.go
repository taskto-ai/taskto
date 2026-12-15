package apps

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/serverkey"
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
	if err != nil || got.Record != "East gate" || got.RecordType != TypeString || got.Kind != EffectCreateDocument || got.RecordID == 0 {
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

func TestEffectNoticeHidesAnotherPersonsRecordFromAMemberWhoOnlyReadsTheirOwn(t *testing.T) {
	f := newFX(t)
	f.allAndOwn()
	f.mustSubmit(f.alice, "effect-notice-2", "East gate", "fail")
	var effect int64
	if err := f.e.db.QueryRow(`SELECT id FROM app_effects WHERE app_id = ? AND kind = 'create_document'`, f.app.ID).Scan(&effect); err != nil {
		t.Fatal(err)
	}
	ref := notifications.Ref{Space: f.shared.ID, App: f.app.ID, Effect: effect}
	if got := f.w().view(f.owner, f.shared, f.app); got.Access.ReadRecords != access.ScopeOwn {
		t.Fatalf("owner reads %v, want own", got.Access.ReadRecords)
	}
	got, err := f.e.s.EffectNotice(context.Background(), f.e.s.access, f.owner.id, f.ws, ref)
	if err != nil || got.RecordID != 0 || got.Record != "" || got.Kind != "" {
		t.Fatalf("notice for a reader of only their own records = %+v, %v", got, err)
	}
	got, err = f.e.s.EffectNotice(context.Background(), f.e.s.access, f.alice.id, f.ws, ref)
	if err != nil || got.Record != "East gate" || got.RecordID == 0 {
		t.Fatalf("notice for the person who may read it = %+v, %v", got, err)
	}
}

func TestFirstFieldLabelKeepsTypedValues(t *testing.T) {
	col := func(f Field) Collection { return Collection{Fields: []Field{f}} }
	for name, tc := range map[string]struct {
		col  Collection
		data map[string]any
		want RecordLabel
	}{
		"text":   {col(Field{Name: "a", Type: TypeString}), map[string]any{"a": "East gate"}, RecordLabel{TypeString, "East gate"}},
		"date":   {col(Field{Name: "a", Type: TypeDate}), map[string]any{"a": "2026-03-04"}, RecordLabel{TypeDate, "2026-03-04"}},
		"number": {col(Field{Name: "a", Type: TypeNumber}), map[string]any{"a": 1234567.5}, RecordLabel{TypeNumber, "1234567.5"}},
		"big":    {col(Field{Name: "a", Type: TypeNumber}), map[string]any{"a": 1e21}, RecordLabel{TypeNumber, "1000000000000000000000"}},
		"choice": {col(Field{Name: "a", Type: TypeChoice, Options: []string{"x"}, OptionLabels: map[string]string{"x": "Ex"}}), map[string]any{"a": "x"}, RecordLabel{TypeString, "Ex"}},
		"empty":  {col(Field{Name: "a", Type: TypeString}), map[string]any{}, RecordLabel{}},
		"none":   {Collection{}, map[string]any{"a": "x"}, RecordLabel{}},
	} {
		if got := firstFieldLabel(tc.col, tc.data); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestEffectListNamesTheRecordWithItsTypedValue(t *testing.T) {
	f := newFX(t)
	f.mustSubmit(f.alice, "effect-label-1", "East gate", "fail")
	list := f.effects(f.alice, "")
	if len(list.Effects) == 0 {
		t.Fatal("no effects")
	}
	for _, v := range list.Effects {
		if v.RecordLabel == nil || v.RecordLabel.Value != "East gate" || v.RecordLabel.Type != TypeString {
			t.Fatalf("effect %d label = %+v", v.ID, v.RecordLabel)
		}
	}
	if _, err := f.e.db.Exec(`UPDATE records SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, f.app.ID); err != nil {
		t.Fatal(err)
	}
	for _, v := range f.effects(f.alice, "").Effects {
		if v.RecordLabel != nil {
			t.Fatalf("deleted record still labelled: %+v", v.RecordLabel)
		}
	}
}

func TestInboxEffectFailureLeavesOutARecordTheCallerNoLongerMayRead(t *testing.T) {
	f := newFX(t)
	f.mustSubmit(f.alice, "effect-inbox-1", "East gate", "fail")
	expect(t, f.owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", f.ws, f.maint.ID, f.alice.id), nil), http.StatusNoContent)
	f.work()
	var id int64
	if err := f.e.db.QueryRow(`SELECT id FROM notifications WHERE user_id = ? AND kind = 'app_effect_failed' ORDER BY id LIMIT 1`, f.alice.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := notifications.New(context.Background(), f.e.db, access.New(f.e.db, f.e.accounts), notifications.Options{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	svc.WithEffectSource(f.e.s)
	mux := http.NewServeMux()
	f.e.accounts.Routes(mux)
	svc.Routes(mux, f.e.accounts)
	previous := f.e.h
	f.e.h = auth.CSRF(mux)
	read := func() notifications.Item {
		rec := f.alice.do(http.MethodGet, fmt.Sprintf("/api/me/notifications/%d", id), nil)
		expect(t, rec, http.StatusOK)
		return decode[notifications.Item](t, rec)
	}
	item := read()
	if item.Params["record"] != "East gate" || item.Params["record_type"] != TypeString || item.Params["record_id"] == "" || item.Params["app"] == "" {
		t.Fatalf("notice params = %v", item.Params)
	}
	if _, err := f.e.db.Exec(`UPDATE records SET created_by = ? WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, f.bob.id, f.app.ID); err != nil {
		t.Fatal(err)
	}
	f.e.h = previous
	f.w().mustSetRoles(f.owner, f.shared, f.app, grant(f.alice.id, access.AppUser))
	f.e.h = auth.CSRF(mux)
	item = read()
	if item.Params["app"] == "" {
		t.Fatalf("the caller can still see the app, got %v", item.Params)
	}
	for _, key := range []string{"record", "record_type", "record_id", "effect_kind"} {
		if v, ok := item.Params[key]; ok {
			t.Fatalf("param %s = %q for a record the caller may no longer read", key, v)
		}
	}
}
