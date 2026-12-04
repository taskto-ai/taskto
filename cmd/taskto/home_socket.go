package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/nodes"
)

var homeSocketRetry = time.Second

func homeSocketPath(cfg config.Config) string {
	path, ok := strings.CutPrefix(cfg.CLIProxyListen, "unix:")
	if !ok || !cfg.Browser || !cfg.PairedComputers || cfg.CLIWorkers != string(cliaccounts.Container) {
		return ""
	}
	return filepath.Join(filepath.Dir(path), config.HomeSocketName)
}

func serveHomeSocket(ctx context.Context, path string, svc *nodes.Service, inflight *drain.Tracker) {
	var last string
	var lastAt time.Time
	for {
		ln, err := nodes.ListenHomeSocket(path)
		if err == nil {
			slog.Info("the home connection's socket is listening")
			if err := svc.ServeHome(ln, inflight); err != nil && !errors.Is(err, nodes.ErrRefused) {
				slog.Error("the home connection's socket stopped", "err", err)
			}
			return
		}
		if err.Error() != last || time.Since(lastAt) >= time.Minute {
			if errors.Is(err, fs.ErrNotExist) {
				slog.Info("the home connection's socket waits for the CLI worker to make the proxy's directory")
			} else {
				slog.Error("the home connection's socket can't listen: browsers can't be routed through a computer until it can", "err", err)
			}
			last, lastAt = err.Error(), time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(homeSocketRetry):
		}
	}
}

func resolvedSocketPath(path string) string {
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return filepath.Clean(path)
		}
		path = wd + string(filepath.Separator) + path
	}
	dir, file := filepath.Split(path)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Join(resolved, file)
}

func homeSocketBeside(proxy string) string {
	dir, _ := filepath.Split(proxy)
	return dir + config.HomeSocketName
}

func checkWorkerSockets(control, proxy string) error {
	if proxy != "" && resolvedSocketPath(control) == resolvedSocketPath(homeSocketBeside(proxy)) {
		return fmt.Errorf("-socket can't be %s: that is the name of the home connection's socket beside -proxy-socket", config.HomeSocketName)
	}
	return nil
}
