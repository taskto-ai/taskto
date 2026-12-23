//go:build linux || darwin

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
)

func localTerminalConfig(t *testing.T, args ...string) config.Config {
	t.Helper()
	cfg, err := config.Load(append([]string{"-data-dir", t.TempDir(), "-addr", "127.0.0.1:0", "-cli-workers", "local"}, args...), func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestLocalTerminalsStartOnlyWhenAskedAndWithAnyTemporaryFolder(t *testing.T) {
	sqlDB := cliWorkersDB(t)
	svc, stop, err := startLocalTerminals(context.Background(), localTerminalConfig(t), sqlDB)
	if err != nil || svc != nil {
		t.Fatalf("without the setting: %v, %v", svc, err)
	}
	stop()
	t.Setenv("TMPDIR", t.TempDir()+"/")
	svc, stop, err = startLocalTerminals(context.Background(), localTerminalConfig(t, "-local-terminals", "-local-terminal-folders", "/srv"), sqlDB)
	if err != nil || svc == nil {
		t.Fatalf("with a temporary folder that ends in a slash: %v, %v", svc, err)
	}
	stop()
}

func TestASavedPublicURLRefusesLocalTerminals(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		saved   []string
		args    []string
		refused bool
	}{
		{"saved, with local terminals", []string{"public_url", "https://tasks.example"}, []string{"-local-terminals"}, true},
		{"saved, without them", []string{"public_url", "https://tasks.example"}, nil, false},
		{"saved and ignored for another reason, without them", []string{"public_url", "https://tasks.example", "smtp_host", "mail.example"}, nil, false},
		{"not saved", nil, []string{"-local-terminals"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := localTerminalConfig(t, c.args...)
			sqlDB, err := db.Open(ctx, filepath.Join(cfg.DataDir, db.FileName))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < len(c.saved); i += 2 {
				if _, err := sqlDB.Exec(`INSERT INTO server_settings (name, value, updated_at) VALUES (?, ?, '2026-12-05T00:00:00Z')`, c.saved[i], c.saved[i+1]); err != nil {
					t.Fatal(err)
				}
			}
			key, err := serverkey.Load(cfg.DataDir)
			if err != nil {
				t.Fatal(err)
			}
			settings, err := serversettings.New(sqlDB, key, cfg, serversettings.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if cfg, err = settings.Overlay(ctx); err != nil {
				t.Fatal(err)
			}
			if err := refuseSavedPublicURL(ctx, cfg, settings); (err != nil) != c.refused {
				t.Errorf("%v, want a refusal: %v", err, c.refused)
			}
		})
	}
}

func TestTheServerChecksAndStopsLocalTerminals(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{"refuseSavedPublicURL(ctx, cfg, settings)", "defer stopLocalTerminals()", "\tstopLocalTerminals()\n\tvar computersErr error\n\terr, computersErr = stopServing("} {
		if !strings.Contains(string(raw), call) {
			t.Errorf("main.go has no %q", call)
		}
	}
}
