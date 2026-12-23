package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/localterm"
	"taskto.ai/taskto/internal/serversettings"
	"taskto.ai/taskto/internal/shellterm"
)

const systemdRun = "/usr/bin/systemd-run"

func startLocalTerminals(ctx context.Context, cfg config.Config, sqlDB *sql.DB) (*localterm.Service, func(), error) {
	if !cfg.LocalTerminals {
		return nil, func() {}, nil
	}
	folders, err := config.ParseLocalTerminalFolders(cfg.LocalTerminalFolders)
	if err != nil {
		return nil, nil, fmt.Errorf("local terminals: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, fmt.Errorf("local terminals: %w", err)
	}
	account, err := shellterm.LookupAccount(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("local terminals: %w", err)
	}
	svc, err := localterm.New(sqlDB, localterm.Options{
		Shell: shellterm.Config{
			Exe: exe, Account: account, TempDir: filepath.Clean(os.TempDir()), Scope: scopeProgram(),
			Path: envOr("PATH", "/usr/local/bin:/usr/bin:/bin"), Lang: envOr("LANG", "C.UTF-8"),
		},
		Folders: folders,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("local terminals: %w", err)
	}
	slog.Warn("local terminals on: the person of this server can open a shell of this server's own account from a browser on this machine, and that shell can read server.key and the database")
	return svc, svc.Close, nil
}

func refuseSavedPublicURL(ctx context.Context, cfg config.Config, settings *serversettings.Service) error {
	if !cfg.LocalTerminals {
		return nil
	}
	list, err := settings.Settings(ctx)
	if err != nil {
		return err
	}
	for _, s := range list.Settings {
		if s.Name == "public_url" && s.SavedIgnored {
			return errors.New("-local-terminals can't be used with the public URL saved in Server admin: start without -local-terminals and clear it there first")
		}
	}
	return nil
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func scopeProgram() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if info, err := os.Stat(systemdRun); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return systemdRun
}
