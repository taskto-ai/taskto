package serversettings

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

func TestTheEffectiveValueIsTheHostsThenTheScreensThenTheDefault(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	host := host(t,
		[]string{"-smtp-host", "smtp.flag.example", "-smtp-from", "flag@example.org", "-audit-retention", "30"},
		map[string]string{"TASKTO_SMTP_FROM": "env@example.org", "TASKTO_SMTP_USERNAME": "robot", "TASKTO_SMTP_" + "PASSWORD_FILE": "/secrets/smtp", "TASKTO_KB_MAX_FILE_SIZE": "9MiB"})
	s := w.service(host, "smtp_host", "smtp_from", "smtp_port", "smtp_username", "kb_max_file_size", "audit_retention", "push_contact", "account_deletion_days")
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'smtp.screen.example', 'x'), ('smtp_from', 'screen@example.org', 'x'),
		('smtp_username', 'screen-user', 'x'), ('kb_max_file_size', '1GiB', 'x'), ('audit_retention', '5', 'x'),
		('push_contact', 'mailto:ops@example.org', 'x'), ('smtp_port', '2525', 'x')`)

	for _, tt := range []struct{ name, value, source, hostSource string }{
		{"smtp_host", "smtp.flag.example", SourceHost, "flag"},
		{"smtp_from", "<flag@example.org>", SourceHost, "flag"},
		{"smtp_username", "robot", SourceHost, "env"},
		{"kb_max_file_size", "9MiB", SourceHost, "env"},
		{"audit_retention", "30", SourceHost, "flag"},
		{"push_contact", "mailto:ops@example.org", SourceScreen, ""},
		{"smtp_port", "2525", SourceScreen, ""},
		{"account_deletion_days", "14", SourceDefault, ""},
		{"smtp_security", "starttls", SourceDefault, ""},
	} {
		got := find(t, s, tt.name)
		if got.Value != tt.value || got.Source != tt.source || got.HostSource != tt.hostSource {
			t.Errorf("%s = %q from %q (%q), want %q from %q (%q)", tt.name, got.Value, got.Source, got.HostSource, tt.value, tt.source, tt.hostSource)
		}
		if tt.source == SourceHost && got.Editable {
			t.Errorf("%s is pinned by the host and still offered for editing", tt.name)
		}
	}
	if got := find(t, s, "push_contact"); !got.Editable || !got.RestartRequired {
		t.Errorf("an unpinned editable setting: %+v", got)
	}
	_ = ctx
}

func TestARowForASettingThatIsNotEditableUnknownOrBootstrapIsInert(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "smtp_host")
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('kb_max_file_size', '1GiB', 'x'), ('nonsense', 'x', 'x'), ('data_dir', '/elsewhere', 'x'), ('addr', ':1', 'x')`)
	cfg, err := s.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != "data" || cfg.Addr != "127.0.0.1:8080" || cfg.KBMaxFileSize != 0 {
		t.Fatalf("a row changed the process: %+v", cfg)
	}
	for _, name := range []string{"kb_max_file_size", "data_dir", "addr"} {
		if got := find(t, s, name); got.Source != SourceDefault || got.Editable || got.SavedIgnored {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestASavedValueStopsApplyingWhenTheHostLaterPinsTheSetting(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('push_contact', 'mailto:old@example.org', 'x')`)
	before := w.service(host(t, nil, nil), "push_contact")
	if got := find(t, before, "push_contact"); got.Source != SourceScreen || got.Value != "mailto:old@example.org" {
		t.Fatalf("before: %+v", got)
	}
	after := w.service(host(t, nil, map[string]string{"TASKTO_PUSH_CONTACT": "mailto:host@example.org"}), "push_contact")
	cfg, err := after.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, after, "push_contact"); got.Source != SourceHost || got.Value != "mailto:host@example.org" || cfg.PushContact != "mailto:host@example.org" {
		t.Fatalf("after: %+v, config %q", got, cfg.PushContact)
	}
}

func TestASecretIsNeverInTheReplyTheLogTheAuditLogOrTheRow(t *testing.T) {
	w := newWorld(t)
	logs := captureLog(t)
	canary := "canary-" + strings.Repeat("x", 3) + "-secret-value"
	s := w.service(host(t, nil, nil), "smtp_password")
	if err := s.Update(context.Background(), w.op, []Change{Set("smtp_password", canary)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Overlay(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, err := s.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(list)
	if strings.Contains(string(body), canary) || strings.Contains(logs.String(), canary) {
		t.Fatal("the secret reached the reply or the log")
	}
	got := find(t, s, "smtp_password")
	if got.Value != StateSet || got.Source != SourceScreen || !got.Secret {
		t.Fatalf("%+v", got)
	}
	var stored []byte
	var plain *string
	if err := w.db.QueryRow(`SELECT sealed, value FROM server_settings WHERE name = 'smtp_password'`).Scan(&stored, &plain); err != nil {
		t.Fatal(err)
	}
	if plain != nil || strings.Contains(string(stored), canary) {
		t.Fatal("the secret is stored in the clear")
	}
	audittest.NoSecrets(t, w.db, map[string]string{"smtp password": canary})
	if value, ok, err := s.Secret(context.Background(), "smtp_password"); err != nil || !ok || value != canary {
		t.Fatalf("the consumer's read: %q %v %v", value, ok, err)
	}
}

func TestASealedRowOpensOnlyUnderItsOwnNameAndABrokenOneIsNotSet(t *testing.T) {
	w := newWorld(t)
	descs := editable("smtp_password")
	descs = append(descs, Descriptor{Name: "other_secret", Group: GroupEmail, Secret: true, ScreenOnly: true, Editable: true})
	s, err := New(w.db, w.key, host(t, nil, nil), Options{Descriptors: descs})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Update(ctx, w.op, []Change{Set("smtp_password", "the-password")}); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO server_settings (name, sealed, updated_at) SELECT 'other_secret', sealed, 'x' FROM server_settings WHERE name = 'smtp_password'`)
	if got := find(t, s, "other_secret"); got.Value != StateNotSet || got.Source != SourceDefault || !got.SavedIgnored {
		t.Fatalf("a blob sealed for another name reads as %+v", got)
	}
	if _, ok, _ := s.Secret(ctx, "other_secret"); ok {
		t.Fatal("a blob sealed for another name was opened")
	}
	w.exec(`UPDATE server_settings SET sealed = x'00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff' WHERE name = 'smtp_password'`)
	if got := find(t, s, "smtp_password"); got.Value != StateNotSet || got.Source != SourceDefault || !got.SavedIgnored {
		t.Fatalf("a broken blob reads as %+v", got)
	}
	if _, ok, _ := s.Secret(ctx, "smtp_password"); ok {
		t.Fatal("a broken blob was opened")
	}
}

func TestAHostPasswordFileMakesTheSecretSetFromTheHostWhateverTheScreenHolds(t *testing.T) {
	w := newWorld(t)
	pinned := host(t, []string{"-smtp-host", "smtp.example.org", "-smtp-from", "a@example.org", "-smtp-username", "robot", "-smtp-password-file", "/secrets/smtp"}, nil)
	s := w.service(pinned, "smtp_password")
	if got := find(t, s, "smtp_password"); got.Value != StateSet || got.Source != SourceHost || got.HostSource != "flag" || got.Editable {
		t.Fatalf("with the host's file: %+v", got)
	}
	err := s.Update(context.Background(), w.op, []Change{Set("smtp_password", "from-the-screen")})
	wantKind(t, err, KindPinned)
	if w.rows() != 0 {
		t.Fatal("a refused write left a row")
	}
	free := w.service(host(t, nil, nil), "smtp_password")
	if got := find(t, free, "smtp_password"); got.Value != StateNotSet || got.Source != SourceDefault {
		t.Fatalf("with nothing: %+v", got)
	}
}

func TestASecretTheStartIgnoredIsNotHandedToAConsumer(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.service(host(t, nil, nil), "smtp_password", "smtp_host")
	if err := s.Update(ctx, w.op, []Change{Set("smtp_password", "the-password")}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Secret(ctx, "smtp_password"); ok {
		t.Fatal("a secret saved after the start is not the one the process runs with")
	}
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if value, ok, _ := s.Secret(ctx, "smtp_password"); !ok || value != "the-password" {
		t.Fatalf("an applied secret: %q %v", value, ok)
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'smtp.example.org', 'x')`)
	if got := find(t, s, "smtp_password"); got.Value != StateNotSet || !got.SavedIgnored {
		t.Fatalf("the reply: %+v", got)
	}
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Secret(ctx, "smtp_password"); ok {
		t.Fatal("a consumer was given a secret the start would ignore")
	}
}
