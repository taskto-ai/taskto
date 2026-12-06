package serversettings

import (
	"context"
	"testing"
)

func TestAReplacedSecretIsNotHandedToAConsumerBeforeARestart(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.service(host(t, nil, nil), "test_secret")
	if err := s.Update(ctx, w.op, []Change{Set("test_secret", "the-first-password")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("test_secret", "the-replacement")}); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "test_secret"); !got.PendingRestart {
		t.Fatalf("a replaced secret waits for a restart: %+v", got)
	}
	if value, ok, err := s.Secret(ctx, "test_secret"); err != nil || !ok || value != "the-first-password" {
		t.Fatalf("the process runs with the first password: %q %v %v", value, ok, err)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("test_secret")}); err != nil {
		t.Fatal(err)
	}
	if value, ok, _ := s.Secret(ctx, "test_secret"); !ok || value != "the-first-password" {
		t.Fatalf("a cleared secret is still the running one: %q %v", value, ok)
	}
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Secret(ctx, "test_secret"); ok {
		t.Fatal("after the next start a cleared secret is gone")
	}
}

func TestSavingTheSameSecretAgainChangesNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.service(host(t, nil, nil), "test_secret")
	change := []Change{Set("test_secret", "the-same-password")}
	if err := s.Update(ctx, w.op, change); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, w.op, change); err != nil {
		t.Fatal(err)
	}
	if got := find(t, s, "test_secret"); got.PendingRestart {
		t.Fatalf("the same secret again waits for a restart: %+v", got)
	}
	if w.events() != 1 {
		t.Fatalf("the same secret again recorded %d events, want the one of the first save", w.events())
	}
	if err := s.Update(ctx, w.op, []Change{Set("test_secret", "another-password")}); err != nil {
		t.Fatal(err)
	}
	if w.events() != 2 {
		t.Fatalf("a different secret recorded %d events in all", w.events())
	}
}
