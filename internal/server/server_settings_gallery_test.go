package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/serversettings"
)

type probes struct {
	calls atomic.Int32
	run   func(ctx context.Context, o gallery.Options) (gallery.Verified, error)
}

func (p *probes) probe(ctx context.Context, o gallery.Options) (gallery.Verified, error) {
	p.calls.Add(1)
	if p.run != nil {
		return p.run(ctx, o)
	}
	return p.verified(), nil
}

func (p *probes) verified() gallery.Verified {
	return gallery.Verified{Sequence: 4, SHA256: strings.Repeat("a", 64), ExpiresAt: time.Now().Add(48 * time.Hour)}
}

func settingsGalleryStack(t *testing.T, args []string, p *probes) *stack {
	t.Helper()
	s, _ := settingsStackOptions(t, args, func(descs []serversettings.Descriptor) {
		for i := range descs {
			descs[i].Editable = descs[i].Guarded || descs[i].Name == "push_contact"
			descs[i].RestartRequired = true
		}
	}, false, p.probe)
	return s
}

func settingsGalleryKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub)
}

func settingsGalleryChanges(t *testing.T, egress string) map[string]any {
	t.Helper()
	return changes("app_gallery_url", "https://gallery.example.org/catalog", "app_gallery_key", settingsGalleryKey(t), "app_gallery_egress", egress)
}

func (s *stack) pendingGalleries() int64 { return s.scalar(`SELECT count(*) FROM gallery_pending`) }

func TestAGalleryIsProbedOnlyOnceTheCallerIsAuthorizedToChangeIt(t *testing.T) {
	p := &probes{}
	s := settingsGalleryStack(t, []string{"-trusted-proxies", "192.0.2.0/24"}, p)
	path := settingsPath(s.one)
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	urlOnly := changes("app_gallery_url", "https://gallery.example.org/catalog")

	refused := []struct {
		name string
		do   func() (int, map[string]any)
		code int
		err  string
	}{
		{"no password", func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPatch, path, settingsGalleryChanges(t, "public"))
		}, http.StatusBadRequest, "current_password_required"},
		{"a wrong password", func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPatch, path, guarded(settingsGalleryChanges(t, "public"), map[string]any{"password": "fake-wrong-password"}))
		}, http.StatusForbidden, "wrong_password"},
		{"an access token", func() (int, map[string]any) {
			return s.api(token, http.MethodPatch, path, withPassword(settingsGalleryChanges(t, "public")))
		}, http.StatusForbidden, "token_refused"},
		{"an admin of another workspace", func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, settingsPath(bobs), withPassword(settingsGalleryChanges(t, "public")))
		}, http.StatusForbidden, "operator_only"},
		{"a member", func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, path, withPassword(settingsGalleryChanges(t, "public")))
		}, http.StatusForbidden, "admin_only"},
		{"a widening with no phrase", func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(settingsGalleryChanges(t, "any")))
		}, http.StatusBadRequest, "server_setting_confirmation"},
		{"a url with no key", func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(urlOnly))
		}, http.StatusBadRequest, "server_setting_invalid"},
		{"a batch with a setting the host pins", func() (int, map[string]any) {
			both := settingsGalleryChanges(t, "public")
			both["changes"] = append(both["changes"].([]any), map[string]any{"name": "trusted_proxies", "value": "192.0.2.0/25"})
			return s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(both))
		}, http.StatusConflict, "server_setting_pinned"},
	}
	for _, tt := range refused {
		code, body := tt.do()
		if code != tt.code || body["code"] != tt.err {
			t.Errorf("%s: %d %v", tt.name, code, body)
		}
	}
	if p.calls.Load() != 0 {
		t.Fatalf("%d probes went out for requests that weren't authorized", p.calls.Load())
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 || s.pendingGalleries() != 0 {
		t.Fatal("a refused request wrote")
	}

	code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(settingsGalleryChanges(t, "public")))
	if code != http.StatusOK || p.calls.Load() != 1 {
		t.Fatalf("%d %v after %d probes", code, body, p.calls.Load())
	}
	if got := settingNamed(t, body, "app_gallery_url"); got["source"] != "screen" || got["pending_restart"] != true {
		t.Fatalf("%v", got)
	}
	if s.settingRows() != 3 || s.settingEvents() != 3 || s.pendingGalleries() != 1 {
		t.Fatalf("%d rows, %d events, %d staged", s.settingRows(), s.settingEvents(), s.pendingGalleries())
	}
}

func TestTheProbeRunsOutsideTheWriteTransactionAndFreesTheSavingSlot(t *testing.T) {
	var s *stack
	var nested int
	p := &probes{}
	p.run = func(ctx context.Context, o gallery.Options) (gallery.Verified, error) {
		wrote := make(chan error, 1)
		go func() {
			_, err := s.db.ExecContext(ctx, `UPDATE users SET name = name WHERE id = ?`, s.alice.id)
			wrote <- err
		}()
		done := make(chan int, 1)
		go func() {
			code, _ := s.patchSettings(s.alice.cookie, s.one, changes("push_contact", "mailto:ops@example.org"))
			done <- code
		}()
		select {
		case err := <-wrote:
			if err != nil {
				t.Errorf("a write during the probe: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the probe runs inside the write transaction: another write waited")
		}
		select {
		case nested = <-done:
		case <-time.After(5 * time.Second):
			t.Error("the probe holds the saving slot: another save waited")
		}
		return p.verified(), nil
	}
	s = settingsGalleryStack(t, nil, p)
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(settingsGalleryChanges(t, "public"))); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if nested != http.StatusOK && nested != 0 {
		t.Fatalf("the save made during the probe: %d", nested)
	}
}

func TestACatalogThatDoesNotVerifyRefusesTheChangeAndARetryWorks(t *testing.T) {
	p := &probes{}
	failures := []string{gallery.CodeSignatureInvalid, gallery.CodeUnreachable, gallery.CodeExpired, gallery.CodeCatalogInvalid, gallery.CodeAppInvalid, gallery.CodeRollback}
	reasons := []string{"signature", "fetch", "expired", "parse", "app", "rollback"}
	var next int
	p.run = func(context.Context, gallery.Options) (gallery.Verified, error) {
		if next < len(failures) {
			next++
			return gallery.Verified{}, &gallery.Error{Code: failures[next-1], Detail: "a catalog detail that is not shown"}
		}
		return p.verified(), nil
	}
	s := settingsGalleryStack(t, nil, p)
	body := withPassword(settingsGalleryChanges(t, "public"))
	for i, reason := range reasons {
		code, got := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), body)
		params, _ := got["params"].(map[string]any)
		if code != http.StatusBadRequest || got["code"] != "server_setting_gallery_unverified" || params["reason"] != reason {
			t.Fatalf("%s: %d %v", failures[i], code, got)
		}
		if s.settingRows() != 0 || s.settingEvents() != 0 || s.pendingGalleries() != 0 {
			t.Fatalf("%s: a refused change wrote", failures[i])
		}
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), body); code != http.StatusOK {
		t.Fatalf("the retry: %d %v", code, got)
	}
}

func TestAChangeMadeWhileTheProbeRanIsNotSavedOnTheOldProbe(t *testing.T) {
	p := &probes{}
	s := settingsGalleryStack(t, nil, p)
	p.run = func(context.Context, gallery.Options) (gallery.Verified, error) {
		s.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('app_gallery_egress', '10.0.0.0/8', 'x')`)
		return p.verified(), nil
	}
	moved := changes("app_gallery_url", "https://gallery.example.org/catalog", "app_gallery_key", settingsGalleryKey(t))
	code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(moved))
	params, _ := body["params"].(map[string]any)
	if code != http.StatusBadRequest || body["code"] != "server_setting_gallery_unverified" || params["reason"] != "changed" {
		t.Fatalf("%d %v", code, body["code"])
	}
	if s.settingRows() != 1 || s.settingEvents() != 0 || s.pendingGalleries() != 0 {
		t.Fatalf("%d rows, %d events, %d staged", s.settingRows(), s.settingEvents(), s.pendingGalleries())
	}
}

func TestAnOperatorWhoLostTheRoleWhileTheProbeRanSavesNothing(t *testing.T) {
	p := &probes{}
	s := settingsGalleryStack(t, nil, p)
	p.run = func(context.Context, gallery.Options) (gallery.Verified, error) {
		s.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, s.alice.id)
		return p.verified(), nil
	}
	code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(settingsGalleryChanges(t, "public")))
	if code == http.StatusOK || (body["code"] != "operator_only" && body["code"] != "not_logged_in") {
		t.Fatalf("%d %v", code, body)
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 || s.pendingGalleries() != 0 {
		t.Fatal("wrote after the operator was lost")
	}
}

func TestAGalleryChangeAsksTheSecondStepOnceAndItHoldsForBothChecks(t *testing.T) {
	p := &probes{}
	s := settingsGalleryStack(t, nil, p)
	recovery := s.turnOnTwoFactor(s.alice)
	path := settingsPath(s.one)
	for name, body := range map[string]map[string]any{
		"no code":     withPassword(settingsGalleryChanges(t, "public")),
		"a wrong one": withPassword(settingsGalleryChanges(t, "public"), "code", "000000"),
	} {
		if code, got := s.browser(s.alice.cookie, http.MethodPatch, path, body); code != http.StatusForbidden || got["code"] != "wrong_two_factor_code" {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if p.calls.Load() != 0 || s.settingRows() != 0 {
		t.Fatalf("%d probes and %d rows for a request with no valid code", p.calls.Load(), s.settingRows())
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(settingsGalleryChanges(t, "public"), "code", recovery[0])); code != http.StatusOK {
		t.Fatalf("a valid code, used before the probe and again to save: %d %v", code, got)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(settingsGalleryChanges(t, "public,hooks.example.org"), "code", recovery[0])); code != http.StatusForbidden || got["code"] != "wrong_two_factor_code" {
		t.Errorf("a recovery code used twice: %d %v", code, got)
	}
	if p.calls.Load() != 1 {
		t.Fatalf("%d probes", p.calls.Load())
	}
}

func TestAGalleryAddressTooLongToStageIsRefusedBeforeAnyRequest(t *testing.T) {
	p := &probes{}
	s := settingsGalleryStack(t, nil, p)
	address := "https://gallery.example.org/" + strings.Repeat("a", 2050)
	patch := changes("app_gallery_url", address, "app_gallery_key", settingsGalleryKey(t))
	code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(patch))
	if code != http.StatusBadRequest || body["code"] != "server_setting_invalid" || p.calls.Load() != 0 {
		t.Fatalf("a gallery address of 2078 characters: HTTP %d %v, %d probes", code, body, p.calls.Load())
	}
}

func TestAGalleryAddressThatGrowsPastTheLimitOnceEscapedIsRefusedBeforeAnyRequest(t *testing.T) {
	p := &probes{}
	s := settingsGalleryStack(t, nil, p)
	address := "https://gallery.example.org/" + strings.Repeat("a ", 566)
	patch := changes("app_gallery_url", address, "app_gallery_key", settingsGalleryKey(t))
	code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(patch))
	if code != http.StatusBadRequest || body["code"] != "server_setting_invalid" || p.calls.Load() != 0 {
		t.Fatalf("a gallery address that is 1160 characters and 2292 once escaped: HTTP %d %v, %d probes", code, body, p.calls.Load())
	}
}
