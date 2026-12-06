package serversettings

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestWithNoRowsTheOverlayChangesNothing(t *testing.T) {
	w := newWorld(t)
	h := host(t, []string{"-smtp-host", "smtp.example.org", "-smtp-from", "a@example.org"}, map[string]string{"TASKTO_AUDIT_RETENTION": "30"})
	s := w.service(h, "smtp_host", "smtp_port", "push_contact", "audit_retention")
	cfg, err := s.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, h) {
		t.Fatalf("the overlay changed the host's settings:\n%+v\n%+v", cfg, h)
	}
}

func TestTheOverlayAppliesSavedValuesBesideAHostThatPinsOthers(t *testing.T) {
	w := newWorld(t)
	h := host(t, []string{"-public-url", "https://taskto.example.com", "-sso-providers", "/etc/taskto/sso.json"}, nil)
	s := w.service(h, "smtp_host", "smtp_from", "smtp_port", "public_url", "sso_providers")
	if err := s.Update(context.Background(), w.op, []Change{Set("smtp_host", "smtp.example.org"), Set("smtp_from", "a@example.org"), Set("smtp_port", "2525")}); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('public_url', 'https://other.example.com', 'x')`)
	cfg, err := s.Overlay(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTPHost != "smtp.example.org" || cfg.SMTPPort != 2525 || cfg.PublicURL != "https://taskto.example.com" || cfg.SSOProviders != "/etc/taskto/sso.json" {
		t.Fatalf("%+v", cfg)
	}
	if h.SMTPHost != "" {
		t.Fatal("the overlay changed the host's own config")
	}
}

func TestSavedValuesThatNoLongerPassTheChecksOfAStartAreAllIgnoredAndTheServerStarts(t *testing.T) {
	w := newWorld(t)
	logs := captureLog(t)
	s := w.service(host(t, nil, nil), "smtp_host", "smtp_from", "push_contact")
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'smtp.example.org', 'x'), ('push_contact', 'mailto:ops@example.org', 'x')`)
	cfg, err := s.Overlay(context.Background())
	if err != nil {
		t.Fatalf("a saved combination stopped the start: %v", err)
	}
	if cfg.SMTPHost != "" || cfg.PushContact != "" {
		t.Fatalf("part of an invalid combination applied: %+v", cfg)
	}
	for _, name := range []string{"smtp_host", "push_contact"} {
		if got := find(t, s, name); !got.SavedIgnored || got.Source != SourceDefault {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if strings.Contains(logs.String(), "smtp.example.org") {
		t.Fatal("the log carries a value")
	}
	if err := s.Update(context.Background(), w.op, []Change{Set("smtp_from", "a@example.org")}); err != nil {
		t.Fatalf("completing the combination: %v", err)
	}
	if got := find(t, s, "smtp_host"); got.SavedIgnored || got.Source != SourceScreen {
		t.Fatalf("after completing it: %+v", got)
	}
}

func TestAChangeWaitsForARestartUntilTheProcessRunsWithIt(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	h := host(t, nil, nil)
	s := w.service(h, "push_contact", "smtp_password")
	if got := find(t, s, "push_contact"); got.PendingRestart {
		t.Fatalf("nothing changed yet: %+v", got)
	}
	if err := s.Update(ctx, w.op, []Change{Set("push_contact", "mailto:ops@example.org"), Set("smtp_password", "first-pass")}); err != nil {
		t.Fatal(err)
	}
	if a, b := find(t, s, "push_contact"), find(t, s, "smtp_password"); !a.PendingRestart || !b.PendingRestart {
		t.Fatalf("a saved change isn't marked as waiting: %+v %+v", a, b)
	}
	restarted := w.service(h, "push_contact", "smtp_password")
	if _, err := restarted.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := find(t, restarted, "push_contact"), find(t, restarted, "smtp_password"); a.PendingRestart || b.PendingRestart {
		t.Fatalf("after the restart: %+v %+v", a, b)
	}
	if err := restarted.Update(ctx, w.op, []Change{Set("smtp_password", "second-pass")}); err != nil {
		t.Fatal(err)
	}
	if got := find(t, restarted, "smtp_password"); !got.PendingRestart || got.Value != StateSet {
		t.Fatalf("a replaced secret, set before and after: %+v", got)
	}
	if err := restarted.Update(ctx, w.op, []Change{Clear("push_contact")}); err != nil {
		t.Fatal(err)
	}
	if got := find(t, restarted, "push_contact"); !got.PendingRestart || got.Source != SourceDefault || got.Value != "https://taskto.ai" {
		t.Fatalf("a cleared saved value, still running: %+v", got)
	}
}
