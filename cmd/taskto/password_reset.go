package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/lockfile"
)

func runPasswordReset(ctx context.Context, args []string, getenv func(string) string, out, stderr io.Writer) error {
	fs := flag.NewFlagSet("password-reset", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configFile := fs.String("config", "", "server configuration file")
	dataDir := fs.String("data-dir", "", "server data directory")
	origin := fs.String("url", "", "the server's browser address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *origin == "" {
		return errors.New("usage: taskto password-reset -url https://server [ -data-dir dir ] EMAIL")
	}
	url, err := config.ValidatePublicURL(*origin, true)
	if err != nil {
		return fmt.Errorf("server address: %w", err)
	}
	cfg, err := serverConfig(*configFile, *dataDir, getenv, stderr)
	if err != nil {
		return err
	}
	lock, err := lockfile.DataDir(cfg.DataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	path := filepath.Join(cfg.DataDir, db.FileName)
	if _, err := os.Stat(path); err != nil {
		return err
	}
	database, err := db.Open(ctx, path)
	if err != nil {
		return err
	}
	defer database.Close()
	svc := auth.New(database, auth.Options{})
	defer func() { _ = svc.Shutdown(context.Background()) }()
	token, expires, err := svc.HostReset(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s/reset-password#%s\nExpires: %s\n", url, token, expires)
	return err
}
