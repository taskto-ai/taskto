package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/serverkey"
)

func startedRun(t *testing.T, cfg config.Config) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { addrc <- a }) }()
	var addr net.Addr
	select {
	case addr = <-addrc:
	case err := <-done:
		cancel()
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("run didn't start listening")
	}
	return "http://" + addr.String(), func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("run after cancel: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("run didn't stop")
		}
	}
}

func loginMethodIDs(t *testing.T, base string) []string {
	t.Helper()
	resp, err := http.Get(base + "/api/login/methods")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		SSO []struct {
			ID string `json:"id"`
		} `json:"sso"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range body.SSO {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestProvidersSavedOnTheScreenAreOfferedByARunStartedOnTheSameDataDirectory(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.PublicURL = "https://taskto.example.com"

	_, stop := startedRun(t, cfg)
	stop()

	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(cfg.DataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := sqlDB.Exec(`INSERT INTO users (email, name, password_hash) VALUES ('op@example.com', 'op', 'x')`)
	if err != nil {
		t.Fatal(err)
	}
	actor, _ := res.LastInsertId()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := "stored-" + "secret-value"
	if _, _, err := auth.NewSSOStore(sqlDB, key).Put(ctx, tx, actor, auth.SSOInput{ID: "idp", Name: "Idp", Issuer: "https://idp.example.com/",
		ClientID: "taskto", ClientSecret: &secret}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	base, stop := startedRun(t, cfg)
	if got := loginMethodIDs(t, base); len(got) != 1 || got[0] != "idp" {
		t.Errorf("after a restart the saved provider is offered as %v", got)
	}
	stop()

	pinned, err := config.LoadFrom([]string{"-public-url", cfg.PublicURL, "-addr", "127.0.0.1:0", "-data-dir", cfg.DataDir, "-sso-providers="}, func(string) (string, bool) { return "", false }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	base, stop = startedRun(t, pinned)
	if got := loginMethodIDs(t, base); len(got) != 0 {
		t.Errorf("under a host pin the saved provider is offered as %v", got)
	}
	stop()
}
