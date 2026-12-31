package main

import (
	"io"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
)

func TestOnlyANewInstallWithAPublicURLStartsByRefusingOtherNames(t *testing.T) {
	for name, tc := range map[string]struct {
		args  []string
		saved string
		used  bool
		want  string
		rows  int
	}{
		"a new install with a public URL":    {args: []string{"-public-url", "https://tasks.example.com"}, want: "refuse", rows: 1},
		"a new install with a saved choice":  {args: []string{"-public-url", "https://tasks.example.com"}, saved: "warn", want: "warn", rows: 1},
		"an upgraded install":                {args: []string{"-public-url", "https://tasks.example.com"}, used: true, want: "warn"},
		"an upgraded install that refuses":   {args: []string{"-public-url", "https://tasks.example.com"}, used: true, saved: "refuse", want: "refuse", rows: 1},
		"a new install without a public URL": {want: "warn"},
		"a new install whose host says warn": {args: []string{"-public-url", "https://tasks.example.com", "-sign-in-host-check", "warn"}, want: "warn"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sqlDB.Close() }()
			if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
				t.Fatal(err)
			}
			if tc.used {
				if _, err := sqlDB.Exec(`INSERT INTO users (email, name, password_hash) VALUES ('owner@example.com', 'Owner', 'x')`); err != nil {
					t.Fatal(err)
				}
			}
			if tc.saved != "" {
				if _, err := sqlDB.Exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('sign_in_host_check', ?, '2026-01-01T00:00:00Z')`, tc.saved); err != nil {
					t.Fatal(err)
				}
			}
			key, err := serverkey.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(tc.args, func(string) string { return "" }, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			settings, err := serversettings.New(sqlDB, key, cfg, serversettings.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := startRefusingOtherHosts(ctx, sqlDB, settings); err != nil {
					t.Fatal(err)
				}
			}
			got, err := settings.Overlay(ctx)
			if err != nil || got.SignInHostCheckMode() != tc.want {
				t.Fatalf("%q, %v, want %q", got.SignInHostCheckMode(), err, tc.want)
			}
			var rows int
			if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM server_settings`).Scan(&rows); err != nil || rows != tc.rows {
				t.Fatalf("%d saved settings, %v, want %d", rows, err, tc.rows)
			}
		})
	}
}

func TestTheAgentsBrowserIsKeptFromEveryNameOneCanSignInAt(t *testing.T) {
	own := ownAddresses(config.Config{Addr: "0.0.0.0:8080", PublicURL: "https://tasks.example.com", SignInHosts: "tasks.example.net, tasks.example.org:8443"})
	for _, page := range []string{"https://tasks.example.com/", "https://tasks.example.net/", "http://tasks.example.net/", "https://tasks.example.org:8443/"} {
		if !own.CoversURL(page) {
			t.Errorf("%s is open to it", page)
		}
	}
	if own.CoversURL("https://tasks.example.org/") {
		t.Error("another port of the machine is closed to it")
	}
}
