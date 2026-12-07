package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/serverkey"
)

type loginMethods struct {
	Password bool `json:"password"`
	SSO      []struct {
		ID string `json:"id"`
	} `json:"sso"`
}

func methodsOf(t *testing.T, base string) loginMethods {
	t.Helper()
	resp, err := http.Get(base + "/api/login/methods")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out loginMethods
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func withDB(t *testing.T, cfg config.Config, f func(sqlDB *sql.DB, key *serverkey.Key)) {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(cfg.DataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	key, err := serverkey.Load(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	f(sqlDB, key)
}

func TestASavedPasswordSwitchNeedsAUsableProviderAndTheHostsProvidersOverrideIt(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.PublicURL = "https://taskto.example.com"
	_, stop := startedRun(t, cfg)
	stop()

	withDB(t, cfg, func(sqlDB *sql.DB, key *serverkey.Key) {
		res, err := sqlDB.Exec(`INSERT INTO users (email, name, password_hash) VALUES ('op@example.com', 'op', '')`)
		if err != nil {
			t.Fatal(err)
		}
		actor, _ := res.LastInsertId()
		tx, err := sqlDB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		secret := "stored-" + "secret-value"
		if _, _, err := auth.NewSSOStore(sqlDB, key).Put(context.Background(), tx, actor, auth.SSOInput{ID: "idp", Name: "Idp",
			Issuer: "https://idp.example.com/", ClientID: "taskto", ClientSecret: &secret}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', '2026-12-05T00:00:00Z')`); err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/'`); err != nil {
			t.Fatal(err)
		}
	})
	base, stop := startedRun(t, cfg)
	if got := methodsOf(t, base); !got.Password || len(got.SSO) != 0 {
		t.Errorf("with the only provider unusable the saved switch must not apply: %+v", got)
	}
	stop()

	withDB(t, cfg, func(sqlDB *sql.DB, _ *serverkey.Key) {
		if _, err := sqlDB.Exec(`UPDATE sso_providers SET issuer = 'https://idp.example.com/'`); err != nil {
			t.Fatal(err)
		}
	})
	base, stop = startedRun(t, cfg)
	if got := methodsOf(t, base); got.Password || len(got.SSO) != 1 || got.SSO[0].ID != "idp" {
		t.Errorf("with a usable provider the saved switch applies: %+v", got)
	}
	stop()

	dir := t.TempDir()
	secretFile := filepath.Join(dir, "secret")
	providers := filepath.Join(dir, "sso.json")
	if err := os.WriteFile(secretFile, []byte("host-"+"provider-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(map[string]any{"providers": []any{map[string]any{"id": "host", "name": "Host", "issuer": "http://127.0.0.1:9",
		"client_id": "taskto", "client_secret": map[string]string{"file": secretFile}}}})
	if err := os.WriteFile(providers, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"a replacement file": {"-sso-providers", providers},
		"an empty pin":       {"-sso-providers="},
	} {
		pinned, err := config.Load(append([]string{"-public-url", cfg.PublicURL, "-addr", "127.0.0.1:0", "-data-dir", cfg.DataDir}, args...), func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		base, stop = startedRun(t, pinned)
		got := methodsOf(t, base)
		stop()
		if !got.Password {
			t.Errorf("%s: a saved switch applies under the host's providers: %+v", name, got)
		}
		if name == "a replacement file" && (len(got.SSO) != 1 || got.SSO[0].ID != "host") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
