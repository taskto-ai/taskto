package serversettings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/config"
)

func wantKind(t *testing.T, err error, kind Kind) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != kind {
		t.Fatalf("error = %v, want a %s refusal", err, kind)
	}
}

func TestOnlyTheOperatorWhoIsStillEnabledMayWrite(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "push_contact")
	ctx := context.Background()
	change := []Change{Set("push_contact", "mailto:ops@example.org")}
	for name, who := range map[string]int64{"an admin of another workspace": w.admin, "a member": w.member, "nobody": 9999} {
		if err := s.Update(ctx, who, change); !errors.Is(err, ErrNotOperator) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.op)
	if err := s.Update(ctx, w.op, change); !errors.Is(err, ErrNotOperator) {
		t.Errorf("a disabled operator: %v", err)
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("refused writes left %d rows and %d events", w.rows(), w.events())
	}
	w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.op)
	if err := s.Update(ctx, w.op, change); err != nil {
		t.Fatal(err)
	}
}

func TestAWriteIsRefusedForWhatTheScreenMayNotChange(t *testing.T) {
	w := newWorld(t)
	pinned := host(t, []string{"-push-contact", "mailto:host@example.org", "-public-url", "https://taskto.example.com"}, nil)
	s := w.service(pinned, "push_contact", "smtp_port", "sso_providers", "smtp_password")
	ctx := context.Background()
	for _, tt := range []struct {
		name   string
		change Change
		kind   Kind
	}{
		{"unknown", Set("nonsense", "1"), KindUnknown},
		{"not editable", Set("kb_max_file_size", "1GiB"), KindNotEditable},
		{"bootstrap", Set("data_dir", "/elsewhere"), KindNotEditable},
		{"pinned", Set("push_contact", "mailto:x@example.org"), KindPinned},
		{"a value that stops a start", Set("smtp_port", "70000"), KindInvalid},
		{"a plain value with a NUL", Set("sso_providers", "/etc/a\x00b"), KindInvalid},
		{"a plain value with a control character", Set("sso_providers", "/etc/a\nb"), KindInvalid},
		{"a plain value too long", Set("sso_providers", "/"+strings.Repeat("a", maxValueBytes)), KindInvalid},
		{"a secret with a NUL", Set("smtp_password", "a\x00b"), KindInvalid},
		{"an empty secret", Set("smtp_password", ""), KindInvalid},
		{"a secret with a line break", Set("smtp_password", "a\nb"), KindInvalid},
		{"a secret too long", Set("smtp_password", strings.Repeat("a", maxSecretBytes+1)), KindInvalid},
	} {
		wantKind(t, s.Update(ctx, w.op, []Change{tt.change}), tt.kind)
		if w.rows() != 0 {
			t.Fatalf("%s: a refused write left a row", tt.name)
		}
	}
	wantKind(t, s.Update(ctx, w.op, []Change{Set("smtp_port", "25"), Set("smtp_port", "26")}), KindInvalid)
	if w.events() != 0 {
		t.Fatalf("refused writes recorded %d events", w.events())
	}
	if err := s.Update(ctx, w.op, []Change{Set("sso_providers", "/etc/taskto/sso.json")}); err != nil {
		t.Fatalf("a plain value that is fine: %v", err)
	}
}

func TestABatchIsAllOrNothingAndChecksTheWholeCombination(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "smtp_host", "smtp_from", "smtp_port")
	ctx := context.Background()
	wantKind(t, s.Update(ctx, w.op, []Change{Set("smtp_host", "smtp.example.org")}), KindInvalid)
	wantKind(t, s.Update(ctx, w.op, []Change{Set("smtp_from", "a@example.org"), Set("smtp_port", "99999")}), KindInvalid)
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("a refused batch left %d rows and %d events", w.rows(), w.events())
	}
	if err := s.Update(ctx, w.op, []Change{Set("smtp_host", "smtp.example.org"), Set("smtp_from", "Robot <a@example.org>")}); err != nil {
		t.Fatal(err)
	}
	if w.rows() != 2 || w.events() != 2 {
		t.Fatalf("%d rows and %d events", w.rows(), w.events())
	}
}

func TestAWriterWorkingFromAnOlderViewCannotBreakTheCombination(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "smtp_host", "smtp_from")
	ctx := context.Background()
	if err := s.Update(ctx, w.op, []Change{Set("smtp_host", "smtp.example.org"), Set("smtp_from", "a@example.org")}); err != nil {
		t.Fatal(err)
	}
	rows, events := w.rows(), w.events()
	wantKind(t, s.Update(ctx, w.op, []Change{Clear("smtp_from")}), KindInvalid)
	if w.rows() != rows || w.events() != events {
		t.Fatal("the refused clear changed rows or events")
	}
	if got := find(t, s, "smtp_from"); got.Value != "<a@example.org>" || got.Source != SourceScreen {
		t.Fatalf("%+v", got)
	}
}

func TestWritersAtTheSameTimeNeverLeaveAnInvalidCombination(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "smtp_host", "smtp_from")
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch i % 3 {
			case 0:
				_ = s.Update(ctx, w.op, []Change{Set("smtp_host", "smtp.example.org"), Set("smtp_from", "a@example.org")})
			case 1:
				_ = s.Update(ctx, w.op, []Change{Clear("smtp_from")})
			default:
				_ = s.Update(ctx, w.op, []Change{Clear("smtp_host")})
			}
		}()
	}
	wg.Wait()
	hostRow, fromRow := w.count(`SELECT count(*) FROM server_settings WHERE name = 'smtp_host'`), w.count(`SELECT count(*) FROM server_settings WHERE name = 'smtp_from'`)
	if hostRow == 1 && fromRow == 0 {
		t.Fatal("a host without a sender was saved")
	}
	cfg, err := s.Overlay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Validate(&cfg); err != nil {
		t.Fatal(err)
	}
}

func TestEachChangeIsOneAuditEventInTheSetupWorkspaceAndOnlyClosedValuesAreRecorded(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "push_contact", "smtp_password", "audit_retention")
	ctx := context.Background()
	contact := "https://example.org/?" + strings.Repeat("&", 220)
	if err := s.Update(ctx, w.op, []Change{Set("push_contact", contact), Set("smtp_password", "hunter-two"), Set("audit_retention", "30")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("push_contact", contact)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("push_contact", "https://example.org/?"+strings.Repeat("&", 219)+"x")}); err != nil {
		t.Fatalf("a valid replacement whose escaped form is long: %v", err)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("smtp_password"), Clear("smtp_password_file_nonexistent")}); err == nil {
		t.Fatal("an unknown name in a batch was accepted")
	}
	if w.events() != 4 {
		t.Fatalf("%d events: the repeat of a saved value must record none", w.events())
	}
	details := map[string][]map[string]any{}
	rows, err := w.db.Query(`SELECT details, workspace_id, actor_id, target_type, target_id FROM audit_events WHERE action = 'server_setting_changed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		var workspace, actor, target int64
		var targetType string
		if err := rows.Scan(&raw, &workspace, &actor, &targetType, &target); err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		_ = json.Unmarshal([]byte(raw), &d)
		details[d["setting"].(string)] = append(details[d["setting"].(string)], d)
		if workspace != w.setup || actor != w.op || targetType != "workspace" || target != w.setup {
			t.Fatalf("the event is for workspace %d by %d about %s %d, want the setup workspace %d by the operator", workspace, actor, targetType, target, w.setup)
		}
	}
	if got := details["audit_retention"][0]; got["from"] != "365" || got["to"] != "30" || got["sealed"] != false || len(got) != 4 {
		t.Fatalf("a closed setting's event: %v", got)
	}
	for _, got := range details["push_contact"] {
		if len(got) != 2 || got["sealed"] != false {
			t.Fatalf("a free-text setting's event says more than that it changed: %v", got)
		}
	}
	if secret := details["smtp_password"][0]; len(secret) != 2 || secret["sealed"] != true {
		t.Fatalf("a secret's event says more than that it changed: %v", secret)
	}
}

func TestTheAuditSchemaRefusesTextAPersonTypes(t *testing.T) {
	w := newWorld(t)
	for _, v := range []string{"Robot <a@example.org>", "https://example.org/x", strings.Repeat("1", 33), "a b"} {
		err := audit.Record(context.Background(), w.db, audit.Event{
			Workspace: w.setup, Actor: w.op, Action: audit.ServerSettingChanged, TargetType: audit.TargetWorkspace, Target: w.setup,
			Details: audit.Details{"setting": "audit_retention", "sealed": false, "from": v, "to": "30"},
		})
		if err == nil {
			t.Errorf("%q was accepted as a setting's value in the audit log", v)
		}
	}
}

func TestTheAuditEventIsInTheWritesTransaction(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "push_contact")
	w.exec(`CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'audit down'); END`)
	if err := s.Update(context.Background(), w.op, []Change{Set("push_contact", "mailto:ops@example.org")}); err == nil {
		t.Fatal("a write whose audit event failed succeeded")
	}
	if w.rows() != 0 {
		t.Fatal("the row stayed though its audit event failed")
	}
}

func TestAnUnrelatedWriteRepairsOrIsBlockedOnlyByTheRulesOfAStart(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "workspace_creation", "push_contact")
	ctx := context.Background()
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('workspace_creation', 'retired-mode', 'x')`)
	logs := captureLog(t)
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "workspace_creation"); !got.SavedIgnored || got.Value != "admins" || got.Source != SourceDefault {
		t.Fatalf("a row the setter now refuses: %+v", got)
	}
	if strings.Contains(logs.String(), "retired-mode") || !strings.Contains(logs.String(), "workspace_creation") {
		t.Fatalf("the log names the setting and never the value: %s", logs)
	}
	if err := s.Update(ctx, w.op, []Change{Set("push_contact", "mailto:ops@example.org")}); err != nil {
		t.Fatalf("an unrelated write blocked by a bad saved row: %v", err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("workspace_creation", "anyone")}); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "workspace_creation"); got.SavedIgnored || got.Value != "anyone" || got.Source != SourceScreen {
		t.Fatalf("replaced: %+v", got)
	}
	w.exec(`UPDATE server_settings SET value = 'retired-mode' WHERE name = 'workspace_creation'`)
	if err := s.Update(ctx, w.op, []Change{Clear("workspace_creation")}); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "workspace_creation"); got.SavedIgnored || got.Source != SourceDefault {
		t.Fatalf("cleared: %+v", got)
	}
}
