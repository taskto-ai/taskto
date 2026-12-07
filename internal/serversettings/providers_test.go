package serversettings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

const testSecret = "canary-" + "provider" + "-secret"

var withPublicURL = []string{"-public-url", "https://taskto.example.com"}

func input(id string, secret string) auth.SSOInput {
	in := auth.SSOInput{ID: id, Name: "Provider " + id, Issuer: "https://" + id + ".example.com/", ClientID: "client-" + id}
	if secret != "" {
		in.ClientSecret = &secret
	}
	return in
}

func (w *world) change(s *Service, actor int64, c providerChange) error {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.ChangeProvider(context.Background(), tx, actor, c, auth.SignIn{}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return nil
}

func (w *world) save(s *Service, id, secret string) {
	w.t.Helper()
	if err := w.change(s, w.op, providerChange{id: id, in: input(id, secret)}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) providerRows() int {
	return w.count(`SELECT count(*) FROM sso_providers`)
}

func (w *world) providerEvents() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'sso_provider_%'`)
}

func TestTheScreenNeverSetsThePathOfTheProvidersFile(t *testing.T) {
	for _, d := range Registry() {
		if d.Name == "sso_providers" && (d.Editable || d.Guarded) {
			t.Fatalf("%+v", d)
		}
	}
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil))
	err := s.Update(context.Background(), w.op, []Change{Set("sso_providers", "/etc/taskto/sso.json")})
	refusal(t, err, KindNotEditable, "")
	if w.rows() != 0 {
		t.Fatal("wrote a row")
	}
}

func TestOnlyTheOperatorSavesAProviderAndARefusalWritesNothing(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil))
	for _, actor := range []int64{w.admin, w.member, 9999} {
		err := w.change(s, actor, providerChange{id: "a", in: input("a", testSecret)})
		if !errors.Is(err, ErrNotOperator) {
			t.Fatalf("actor %d: %v", actor, err)
		}
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.op)
	if err := w.change(s, w.op, providerChange{id: "a", in: input("a", testSecret)}); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("a disabled operator: %v", err)
	}
	if w.providerRows() != 0 || w.providerEvents() != 0 {
		t.Fatal("a refused change wrote")
	}
}

func TestAProviderChangeAndItsAuditEventAreOneTransaction(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil))
	w.exec(`CREATE TRIGGER audit_refused BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'sso_provider_%' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if err := w.change(s, w.op, providerChange{id: "a", in: input("a", testSecret)}); err == nil {
		t.Fatal("the change was saved without its audit event")
	}
	if w.providerRows() != 0 {
		t.Fatal("the row stayed after the event failed")
	}
}

func TestAHostPinKeepsTheProvidersFromBeingChangedOrUsed(t *testing.T) {
	for name, args := range map[string][]string{
		"a file":     append([]string{"-sso-providers", "/etc/taskto/sso.json"}, withPublicURL...),
		"empty path": append([]string{"-sso-providers="}, withPublicURL...),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			plain := w.service(host(t, withPublicURL, nil))
			w.save(plain, "a", testSecret)
			s := w.service(host(t, args, nil))
			refusal(t, w.change(s, w.op, providerChange{id: "b", in: input("b", testSecret)}), KindPinned, "")
			refusal(t, w.change(s, w.op, providerChange{id: "a", remove: true}), KindPinned, "")
			if w.providerRows() != 1 {
				t.Fatal("a pinned host's rows changed")
			}
			got, err := s.RowProviders(context.Background(), host(t, args, nil))
			if err != nil || len(got) != 0 {
				t.Fatalf("rows are used under a pin: %v %v", got, err)
			}
			list, err := s.Providers(context.Background())
			if err != nil || list.PinnedBy == "" || list.PendingRestart || list.Providers[0].Active {
				t.Fatalf("%+v %v", list, err)
			}
		})
	}
}

func TestAProviderNeedsAPublicURLToBeSavedAndToBeUsed(t *testing.T) {
	w := newWorld(t)
	none := w.service(host(t, nil, nil))
	refusal(t, w.change(none, w.op, providerChange{id: "a", in: input("a", testSecret)}), KindInvalid, ReasonPublicURL)
	with := w.service(host(t, withPublicURL, nil))
	w.save(with, "a", testSecret)
	logs := captureLog(t)
	got, err := none.RowProviders(context.Background(), host(t, nil, nil))
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
	if !strings.Contains(logs.String(), "public_url") {
		t.Fatalf("not said: %s", logs)
	}
}

func TestRowsAreOpenedAtStartAndOnlyTheUsableOnesAreUsed(t *testing.T) {
	w := newWorld(t)
	logs := captureLog(t)
	s := w.service(host(t, withPublicURL, nil))
	w.save(s, "a", testSecret)
	w.save(s, "b", testSecret)
	w.save(s, "c", testSecret)
	w.exec(`UPDATE sso_providers SET client_secret = (SELECT client_secret FROM sso_providers WHERE id = 'a') WHERE id = 'b'`)
	w.exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/' WHERE id = 'c'`)
	got, err := s.RowProviders(context.Background(), host(t, withPublicURL, nil))
	if err != nil || len(got) != 1 || got[0].ID != "a" || got[0].ClientSecret != testSecret || !got[0].Screen {
		t.Fatalf("%+v %v", got, err)
	}
	if !strings.Contains(logs.String(), "provider=b") || !strings.Contains(logs.String(), "provider=c") || strings.Contains(logs.String(), testSecret) {
		t.Fatalf("log: %s", logs)
	}
	list, err := s.Providers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, p := range list.Providers {
		states[p.ID] = p.ClientSecret
	}
	if states["a"] != "set" || states["b"] != "unusable" || states["c"] != "unusable" {
		t.Fatalf("%v", states)
	}
}

func TestACopiedCiphertextOrASplitFieldDoesNotOpen(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil))
	w.save(s, "a", testSecret)
	w.exec(`INSERT INTO sso_providers (id, name, issuer, client_id, client_secret, scopes, trust_email, revision, updated_at)
		SELECT 'copy', name, issuer, client_id, client_secret, scopes, trust_email, revision, updated_at FROM sso_providers WHERE id = 'a'`)
	list, _ := s.Providers(context.Background())
	for _, p := range list.Providers {
		if (p.ID == "a") != (p.ClientSecret == "set") {
			t.Fatalf("%s is %s", p.ID, p.ClientSecret)
		}
	}
}

func TestPendingRestartFollowsWhatWasActuallyLoaded(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil))
	w.save(s, "a", testSecret)
	if _, err := s.RowProviders(ctx, host(t, withPublicURL, nil)); err != nil {
		t.Fatal(err)
	}
	pending := func() bool {
		list, err := s.Providers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list.PendingRestart
	}
	if pending() {
		t.Fatal("pending right after the load")
	}
	other := "another-" + "secret-value"
	steps := []struct {
		name string
		do   func()
	}{
		{"a secret-only change", func() { w.save(s, "a", other) }},
		{"a delete", func() { _ = w.change(s, w.op, providerChange{id: "a", remove: true}) }},
		{"a recreate with a different secret", func() { w.save(s, "a", testSecret+"-2") }},
	}
	for _, step := range steps {
		w.exec(`DELETE FROM sso_providers`)
		w.save(s, "a", testSecret)
		if _, err := s.RowProviders(ctx, host(t, withPublicURL, nil)); err != nil {
			t.Fatal(err)
		}
		step.do()
		if !pending() {
			t.Errorf("%s: not pending", step.name)
		}
	}
	if _, err := s.RowProviders(ctx, host(t, withPublicURL, nil)); err != nil {
		t.Fatal(err)
	}
	if pending() {
		t.Fatal("still pending after the next load")
	}
	if err := w.change(s, w.op, providerChange{id: "a", remove: true}); err != nil {
		t.Fatal(err)
	}
	if !pending() {
		t.Fatal("deleting the last displayed row isn't pending")
	}
}

func TestRemovingTheLastUsableProviderWithPasswordsOffIsRefused(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil), "disable_password_login")
	w.save(s, "a", testSecret)
	w.save(s, "b", testSecret)
	w.exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/' WHERE id = 'b'`)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', 'x')`)
	cfg, err := s.Overlay(ctx)
	if err != nil || !cfg.DisablePasswordLogin {
		t.Fatalf("%+v %v", cfg, err)
	}
	events := w.providerEvents()
	refusal(t, w.change(s, w.op, providerChange{id: "a", remove: true}), KindInvalid, ReasonLastProvider)
	if w.providerRows() != 2 || w.providerEvents() != events {
		t.Fatal("the last usable provider was removed")
	}
	if err := w.change(s, w.op, providerChange{id: "b", remove: true}); err != nil {
		t.Fatalf("removing an unusable one: %v", err)
	}
	w.exec(`DELETE FROM server_settings`)
	if err := w.change(s, w.op, providerChange{id: "a", remove: true}); err != nil {
		t.Fatalf("with passwords on: %v", err)
	}
}

func TestSavedProvidersWithoutAPublicURLDoNotDropOtherSavedSettings(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	with := w.service(host(t, withPublicURL, nil))
	w.save(with, "a", testSecret)
	s := w.service(host(t, nil, nil), "push_contact")
	if err := s.Update(ctx, w.op, []Change{Set("push_contact", "mailto:ops@example.org")}); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.Overlay(ctx)
	if err != nil || cfg.PushContact != "mailto:ops@example.org" || cfg.SSORows {
		t.Fatalf("%+v %v", cfg, err)
	}
}

func loginMethods(t *testing.T, w *world, providers []auth.SSOProvider) []string {
	t.Helper()
	accounts := auth.New(w.db, auth.Options{SSO: providers, PublicURL: "https://taskto.example.com", Key: w.key})
	mux := http.NewServeMux()
	accounts.Routes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/login/methods", nil))
	var body struct {
		SSO []struct {
			ID string `json:"id"`
		} `json:"sso"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range body.SSO {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestASavedProviderIsOfferedAfterARestartAndAHostPinAddedBetweenBootsTurnsItOff(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.save(w.service(host(t, withPublicURL, nil)), "idp", testSecret)

	boot := func(args []string) []string {
		cfg := host(t, args, nil)
		s := w.service(cfg)
		overlaid, err := s.Overlay(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var providers []auth.SSOProvider
		if overlaid.SSOProviders == "" {
			if providers, err = s.RowProviders(ctx, overlaid); err != nil {
				t.Fatal(err)
			}
		}
		return loginMethods(t, w, providers)
	}
	if got := boot(withPublicURL); len(got) != 1 || got[0] != "idp" {
		t.Fatalf("after a restart: %v", got)
	}
	if got := boot(append([]string{"-sso-providers="}, withPublicURL...)); len(got) != 0 {
		t.Fatalf("under an empty path pin: %v", got)
	}
	if got := boot(nil); len(got) != 0 {
		t.Fatalf("with no public URL: %v", got)
	}
	if got := boot(withPublicURL); len(got) != 1 {
		t.Fatalf("the rows are kept for the next boot: %v", got)
	}
}

func TestRowsAreNotCountedAsProvidersUnderAHostPinSoPasswordsStayOn(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.save(w.service(host(t, withPublicURL, nil)), "idp", testSecret)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', 'x')`)
	pinned := host(t, append([]string{"-sso-providers="}, withPublicURL...), nil)
	cfg, err := w.service(pinned, "disable_password_login").Overlay(ctx)
	if err != nil || cfg.DisablePasswordLogin || cfg.SSORows {
		t.Fatalf("passwords would be off with no provider to sign in with: %+v %v", cfg, err)
	}
	cfg, err = w.service(host(t, withPublicURL, nil), "disable_password_login").Overlay(ctx)
	if err != nil || !cfg.DisablePasswordLogin || !cfg.SSORows {
		t.Fatalf("with no pin: %+v %v", cfg, err)
	}
}

func TestPendingRestartFollowsThePublicURLTheRunningCallbacksUse(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	boot := func() *Service {
		s := w.service(host(t, nil, nil), "public_url")
		cfg, err := s.Overlay(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.RowProviders(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		return s
	}
	pending := func(s *Service) bool {
		list, err := s.Providers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list.PendingRestart
	}
	setup := w.service(host(t, nil, nil), "public_url")
	if err := setup.Update(ctx, w.op, []Change{Set("public_url", "https://taskto.example.com")}); err != nil {
		t.Fatal(err)
	}
	w.save(setup, "a", testSecret)

	s := boot()
	if pending(s) {
		t.Fatal("pending right after the load")
	}
	w.exec(`UPDATE server_settings SET value = 'https://other.example.com' WHERE name = 'public_url'`)
	if !pending(s) {
		t.Error("a saved public URL that differs from the running callbacks' isn't pending")
	}
	w.exec(`UPDATE server_settings SET value = 'https://taskto.example.com' WHERE name = 'public_url'`)
	if pending(s) {
		t.Error("the URL back to the running one is still pending")
	}
	w.exec(`DELETE FROM server_settings WHERE name = 'public_url'`)
	if !pending(s) {
		t.Error("clearing the public URL stops the running providers at the next start and isn't pending")
	}
	withoutURL := boot()
	if pending(withoutURL) {
		t.Error("after a start with no public URL, nothing is left to load and the list is still pending")
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('public_url', 'https://taskto.example.com', 'x')`)
	if !pending(withoutURL) {
		t.Error("setting the URL after a start without one needs a restart to activate the rows")
	}
}

func TestChangingThePublicURLWithoutProofIsRefusedOnceAProviderIsSaved(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "public_url")
	if err := s.Update(ctx, w.op, []Change{Set("public_url", "https://taskto.example.com")}); err != nil {
		t.Fatal(err)
	}
	w.save(s, "a", testSecret)
	events := w.events()
	refusal(t, s.Update(ctx, w.op, []Change{Set("public_url", "https://other.example.com")}), KindProof, "")
	if w.events() != events {
		t.Fatal("a refused change recorded an event")
	}
	var v string
	if err := w.db.QueryRow(`SELECT value FROM server_settings WHERE name = 'public_url'`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != "https://taskto.example.com" {
		t.Fatalf("the URL is now %q", v)
	}
}
