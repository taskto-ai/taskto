package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/lockfile"
)

const grantAdminUsage = "usage: taskto grant-admin [-config file] [-data-dir dir] -workspace ID EMAIL"

func runGrantAdmin(ctx context.Context, args []string, getenv func(string) string, out, stderr io.Writer) error {
	fs := flag.NewFlagSet("grant-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configFile := fs.String("config", "", "server configuration file")
	dataDir := fs.String("data-dir", "", "server data directory")
	workspace := fs.String("workspace", "", "the id of the workspace to give an admin back to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := strconv.ParseInt(*workspace, 10, 64)
	if fs.NArg() != 1 || err != nil || id <= 0 {
		return errors.New(grantAdminUsage)
	}
	email := fs.Arg(0)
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
	joined, err := svc.HostGrantAdmin(ctx, id, email)
	if err != nil {
		return err
	}
	how := "is now an admin of"
	if joined {
		how = "was added as an admin to"
	}
	_, err = fmt.Fprintf(out, "taskto grant-admin: %s %s workspace %d; recorded in its audit log\n", email, how, id)
	return err
}
