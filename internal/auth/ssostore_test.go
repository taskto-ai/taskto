package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/serverkey"
)

const endpointKey = "token" + "_endpoint"

const storeSecret = "canary-" + "store" + "-secret"

func newStore(t *testing.T) (*SSOStore, *env) {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, Options{Key: key})
	if _, err := e.db.Exec(`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'op@example.com', 'op', 'x')`); err != nil {
		t.Fatal(err)
	}
	return NewSSOStore(e.db, key), e
}

func put(t *testing.T, st *SSOStore, in SSOInput) (bool, bool, error) {
	t.Helper()
	tx, err := st.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	created, replaced, err := st.Put(context.Background(), tx, 1, in)
	if err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return created, replaced, nil
}

func input(secret *string) SSOInput {
	return SSOInput{ID: "idp", Name: "Idp", Issuer: "https://idp.example/tenant", ClientID: "-app", ClientSecret: secret}
}

func secretOf(s string) *string { return &s }

func state(t *testing.T, st *SSOStore, id string) SSORow {
	t.Helper()
	rows, err := st.List(context.Background(), st.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no provider %s", id)
	return SSORow{}
}

func TestTheSealingBindsTheIdIssuerAndClientWithoutAmbiguity(t *testing.T) {
	a := ssoSealAD("idp", "https://idp.example/tenant", "-app")
	b := ssoSealAD("idp", "https://idp.example/tenant-", "app")
	c := ssoSealAD("idp-", "https://idp.example/tenant", "app")
	if bytes.Equal(a, b) || bytes.Equal(a, c) || bytes.Equal(b, c) {
		t.Fatal("two different providers are sealed for the same recipient")
	}
	st, e := newStore(t)
	if _, _, err := put(t, st, input(secretOf(storeSecret))); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]string{
		"the issuer":     `UPDATE sso_providers SET issuer = 'https://idp.example/tenant-', client_id = 'app'`,
		"the client id":  `UPDATE sso_providers SET client_id = 'other'`,
		"the id":         `UPDATE sso_providers SET id = 'copy'`,
		"the issuer too": `UPDATE sso_providers SET issuer = 'https://other.example/tenant'`,
	} {
		if _, err := e.db.Exec(edit); err != nil {
			t.Fatal(err)
		}
		rows, _ := st.List(context.Background(), e.db)
		if rows[0].Usable() || rows[0].Secret != SecretUnusable {
			t.Errorf("a row edited in %s still opens", name)
		}
		if _, err := e.db.Exec(`DELETE FROM sso_providers`); err != nil {
			t.Fatal(err)
		}
		if _, _, err := put(t, st, input(secretOf(storeSecret))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestASecretIsKeptOnlyForTheSameIssuerAndClientOfARowThatOpens(t *testing.T) {
	st, e := newStore(t)
	if _, _, err := put(t, st, input(nil)); !errors.Is(err, ErrSSOSecretRequired) {
		t.Fatalf("a new provider with no secret: %v", err)
	}
	if created, replaced, err := put(t, st, input(secretOf(storeSecret))); err != nil || !created || !replaced {
		t.Fatalf("%v %v %v", created, replaced, err)
	}
	renamed := input(nil)
	renamed.Name = "Renamed"
	renamed.TrustEmail = true
	if created, replaced, err := put(t, st, renamed); err != nil || created || replaced {
		t.Fatalf("a name-only edit: %v %v %v", created, replaced, err)
	}
	if r := state(t, st, "idp"); !r.Usable() || r.provider.ClientSecret != storeSecret || r.Name != "Renamed" || !r.TrustEmail {
		t.Fatalf("%+v", r)
	}
	for name, change := range map[string]func(*SSOInput){
		"the issuer":    func(in *SSOInput) { in.Issuer = "https://idp.example/tenant-" },
		"the client id": func(in *SSOInput) { in.ClientID = "app" },
	} {
		in := input(nil)
		change(&in)
		if _, _, err := put(t, st, in); !errors.Is(err, ErrSSOSecretRequired) {
			t.Errorf("changing %s with no secret: %v", name, err)
		}
	}
	if _, err := e.db.Exec(`UPDATE sso_providers SET client_secret = x'0102030405'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := put(t, st, input(nil)); !errors.Is(err, ErrSSOSecretRequired) {
		t.Fatalf("a corrupt ciphertext is kept: %v", err)
	}
	if _, replaced, err := put(t, st, input(secretOf(storeSecret))); err != nil || !replaced {
		t.Fatalf("a new secret repairs it: %v %v", replaced, err)
	}
}

func TestASecretMustBeUsable(t *testing.T) {
	st, _ := newStore(t)
	for name, secret := range map[string]string{"empty": "", "long": strings.Repeat("x", maxSSOSecretBytes+1), "newline": "a\nb", "nul": "a\x00b"} {
		if _, _, err := put(t, st, input(&secret)); !errors.Is(err, ErrSSOSecretInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, in := range map[string]SSOInput{
		"an http issuer": {ID: "idp", Name: "x", Issuer: "http://localhost:9000", ClientID: "c", ClientSecret: secretOf(storeSecret)},
		"a bad id":       {ID: "Idp", Name: "x", Issuer: "https://idp.example", ClientID: "c", ClientSecret: secretOf(storeSecret)},
		"no client":      {ID: "idp", Name: "x", Issuer: "https://idp.example", ClientSecret: secretOf(storeSecret)},
	} {
		var field *SSOFieldError
		if _, _, err := put(t, st, in); !errors.As(err, &field) {
			t.Errorf("%s: %v", name, err)
		}
	}
	rows, _ := st.List(context.Background(), st.db)
	if len(rows) != 0 {
		t.Fatal("a refused provider was kept")
	}
}

func TestTheNumberOfScreenProvidersIsBounded(t *testing.T) {
	st, _ := newStore(t)
	for i := 0; i < MaxScreenProviders; i++ {
		in := input(secretOf(storeSecret))
		in.ID = "p" + string(rune('a'+i))
		if _, _, err := put(t, st, in); err != nil {
			t.Fatal(err)
		}
	}
	extra := input(secretOf(storeSecret))
	extra.ID = "extra"
	if _, _, err := put(t, st, extra); !errors.Is(err, ErrSSOTooMany) {
		t.Fatalf("%v", err)
	}
	again := input(secretOf(storeSecret))
	again.ID = "pa"
	if _, _, err := put(t, st, again); err != nil {
		t.Fatalf("saving one that exists again: %v", err)
	}
}

func TestEverySaveGivesANewRevisionEvenAfterADeleteAndRecreate(t *testing.T) {
	st, e := newStore(t)
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		if _, _, err := put(t, st, input(secretOf(storeSecret))); err != nil {
			t.Fatal(err)
		}
		rev := state(t, st, "idp").Revision
		if seen[rev] {
			t.Fatalf("revision %s repeated", rev)
		}
		seen[rev] = true
		if i == 1 {
			if _, err := e.db.Exec(`DELETE FROM sso_providers`); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAScreenProviderConnectsOnlyToPublicAddresses(t *testing.T) {
	var hits atomic.Int32
	idp := newFakeIdP(t)
	inner := idp.srv.Config.Handler
	idp.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		inner.ServeHTTP(w, r)
	})
	s := newSSOEnvWith(t, idp, func(p *SSOProvider, _ *Options) { p.Screen = true })
	rec := s.browser().do(http.MethodPost, "/api/sso/fake/start", map[string]string{})
	expect(t, rec, http.StatusBadGateway)
	if hits.Load() != 0 {
		t.Fatalf("a screen provider made %d requests to a loopback address", hits.Load())
	}
	file := newSSOEnvWith(t, idp)
	expect(t, file.browser().do(http.MethodPost, "/api/sso/fake/start", map[string]string{}), http.StatusOK)
	if hits.Load() == 0 {
		t.Fatal("a provider of the host's file no longer connects")
	}
}

func TestAScreenProvidersTokenEndpointIsOnTheIssuersOrigin(t *testing.T) {
	original := screenTransport
	screenTransport = func() http.RoundTripper { return http.DefaultTransport }
	t.Cleanup(func() { screenTransport = original })
	at := func(address string) func(*fakeIdP) {
		return func(f *fakeIdP) { f.discovery = map[string]any{endpointKey: address} }
	}
	elsewhere := at("https://elsewhere.example.com/token")
	for name, tt := range map[string]struct {
		screen bool
		setup  func(*fakeIdP)
		want   int
	}{
		"a screen provider, same origin":      {true, nil, http.StatusOK},
		"a screen provider, another origin":   {true, elsewhere, http.StatusBadGateway},
		"a file provider, another origin":     {false, elsewhere, http.StatusOK},
		"a screen provider, a port elsewhere": {true, at("https://127.0.0.1:1/token"), http.StatusBadGateway},
	} {
		s := newSSOEnvWith(t, newFakeIdPWith(t, tt.setup), func(p *SSOProvider, _ *Options) { p.Screen = tt.screen })
		if rec := s.browser().do(http.MethodPost, "/api/sso/fake/start", map[string]string{}); rec.Code != tt.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	for name, tt := range map[string]struct {
		issuer, token string
		want          bool
	}{
		"same origin":            {"https://idp.example/tenant", "https://idp.example/oauth/token", true},
		"another host":           {"https://idp.example", "https://token.example/token", false},
		"another port":           {"https://idp.example", "https://idp.example:8443/token", false},
		"google":                 {"https://accounts.google.com", "https://oauth2.googleapis.com/token", true},
		"google with a slash":    {"https://accounts.google.com/", "https://oauth2.googleapis.com/token", true},
		"a look-alike of google": {"https://accounts.google.com", "https://oauth2.googleapis.com.evil.example/token", false},
		"google on a port":       {"https://accounts.google.com", "https://oauth2.googleapis.com:8443/token", false},
		"the google token host for another issuer": {"https://idp.example", "https://oauth2.googleapis.com/token", false},
	} {
		if got := screenTokenOriginAllowed(tt.issuer, tt.token); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestAFailedExchangeOfAScreenProviderLogsNoSecret(t *testing.T) {
	original := screenTransport
	screenTransport = func() http.RoundTripper { return http.DefaultTransport }
	t.Cleanup(func() { screenTransport = original })
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	idp := newFakeIdPWith(t, func(f *fakeIdP) {
		f.handlers = map[string]http.HandlerFunc{"/token": func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			sent := r.PostForm.Get("client_secret")
			if _, pass, ok := r.BasicAuth(); ok {
				sent = pass
			}
			if sent != storeSecret {
				t.Errorf("the provider was not sent the sealed secret")
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client", "error_description": sent})
		}}
	})
	s := newSSOEnvWith(t, idp, func(p *SSOProvider, _ *Options) { p.Screen = true; p.ClientSecret = storeSecret })
	s.wantFailure(s.signIn(s.browser(), "/", verified("a@example.com")), "sso_failed")
	if !strings.Contains(logs.String(), "the sign-in failed") || strings.Contains(logs.String(), storeSecret) {
		t.Fatalf("log: %s", logs.String())
	}
}

func TestAScreenProviderIsRefusedWhatItsRowOrItsSignInAuditCouldNotHold(t *testing.T) {
	st, _ := newStore(t)
	long := strings.Repeat("a", 513)
	for name, mutate := range map[string]func(*SSOInput){
		"an issuer over 512 characters":   func(in *SSOInput) { in.Issuer = "https://idp.example/" + long },
		"a client id over 512 characters": func(in *SSOInput) { in.ClientID = long },
		"an id that starts with a dash":   func(in *SSOInput) { in.ID = "-idp" },
	} {
		in := input(secretOf(storeSecret))
		mutate(&in)
		_, _, err := put(t, st, in)
		var field *SSOFieldError
		if !errors.As(err, &field) {
			t.Errorf("%s: %v", name, err)
		}
	}
	okay := input(secretOf(storeSecret))
	okay.ID, okay.ClientID = "0-idp", strings.Repeat("c", 512)
	if _, _, err := put(t, st, okay); err != nil {
		t.Fatalf("512 characters and an id that starts with a digit: %v", err)
	}
	wide := input(secretOf(storeSecret))
	wide.ID, wide.ClientID, wide.Issuer = "wide", strings.Repeat("é", 300), "https://idp.example/"+strings.Repeat("é", 300)
	if _, _, err := put(t, st, wide); err != nil {
		t.Fatalf("300 characters of 2 bytes each: %v", err)
	}
	if got := state(t, st, "wide"); !got.Usable() {
		t.Fatalf("a saved row of 300 two-byte characters is left out at start: %+v", got)
	}
}

func TestARowWhoseIDTheSignInAuditRefusesIsLeftOutAtStart(t *testing.T) {
	st, e := newStore(t)
	sealed, err := st.key.Seal([]byte(storeSecret), ssoSealAD("-idp", "https://idp.example/", "app"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO sso_providers (id, name, issuer, client_id, client_secret, scopes, trust_email, revision, updated_at)
		VALUES ('-idp', 'Idp', 'https://idp.example/', 'app', ?, '["openid"]', 0, '00000000000000000000000000000000', 'x')`, sealed); err != nil {
		t.Fatal(err)
	}
	if got := Usable(listRows(t, st)); len(got) != 0 {
		t.Fatalf("a row that could never finish a sign-in is offered: %+v", got)
	}
}

func listRows(t *testing.T, st *SSOStore) []SSORow {
	t.Helper()
	rows, err := st.List(context.Background(), st.db)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
