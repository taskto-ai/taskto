package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/computermodels"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/serverkey"
)

func startCLIWorkers(ctx context.Context, cfg config.Config, sqlDB *sql.DB, key *serverkey.Key) (*cliaccounts.Service, func() error, error) {
	mode, err := cliaccounts.ParseMode(cfg.CLIWorkers)
	if err != nil {
		return nil, nil, err
	}
	if err := cliaccounts.RecordWorker(ctx, sqlDB, mode); err != nil {
		return nil, nil, fmt.Errorf("cli workers: recording the worker's kind: %w", err)
	}
	if mode == cliaccounts.Off {
		svc := cliaccounts.New(sqlDB, mode, nil)
		svc.SetWorkerSocket(cfg.CLIWorkerSocket)
		svc.SetShared(cliaccounts.Shared{Key: key, Egress: egressOf(cfg).Workspace})
		return svc, func() error { svc.Close(); return nil }, nil
	}
	if mode == cliaccounts.Container {
		svc := cliaccounts.New(sqlDB, mode, cliaccounts.RemoteWorker(cliworker.NewRemote(cfg.CLIWorkerSocket)))
		svc.SetWorkerSocket(cfg.CLIWorkerSocket)
		if cfg.Terminals {
			svc.EnableTerminals(ctx, cfg.InsecureCookies)
		}
		slog.Info("cli workers on, in the worker container", "socket", cfg.CLIWorkerSocket)
		stopProxy, err := startCLIProxy(ctx, cfg, svc, key, mode)
		if err != nil {
			svc.Close()
			return nil, nil, err
		}
		svc.StartReconcile()
		return svc, func() error {
			err := stopProxy()
			svc.Close()
			return err
		}, nil
	}
	bins := map[cliworker.CLI]string{}
	for _, cli := range cliworker.Binaries {
		path, err := exec.LookPath(string(cli))
		if err != nil {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			bins[cli] = abs
		}
	}
	root, err := filepath.Abs(filepath.Join(cfg.DataDir, "cli"))
	if err != nil {
		return nil, nil, fmt.Errorf("cli workers: %w", err)
	}
	worker, err := cliworker.New(cliworker.Config{
		Layout:           cliworker.Layout{Root: root},
		Bins:             bins,
		Path:             os.Getenv("PATH"),
		AdoptLegacy:      true,
		OneServer:        true,
		LoginState:       filepath.Dir(root),
		UnsafePrivileged: cfg.UnsafePrivilegedAgents,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("cli workers: %w", err)
	}
	found := make([]string, 0, len(bins))
	for _, cli := range cliworker.Binaries {
		if bins[cli] != "" {
			found = append(found, string(cli))
		}
	}
	slog.Info("cli workers on, in this process", "mode", mode, "clis", found)
	if mode == cliaccounts.LocalUnsafe {
		slog.Warn("cli workers in local-unsafe mode: every user's CLI runs as this server's OS user and can read other users' CLI logins and the server's data, server.key included; use this for development only")
	}
	svc := cliaccounts.New(sqlDB, mode, cliaccounts.LocalWorker(worker))
	svc.SetWorkerSocket(cfg.CLIWorkerSocket)
	if err := svc.Usable(ctx); err != nil && mode == cliaccounts.Local {
		slog.Warn("cli workers are refused while this server has more than one user (local mode has no OS boundary between users)")
	}
	stopProxy, err := startCLIProxy(ctx, cfg, svc, key, mode)
	if err != nil {
		svc.Close()
		worker.Close()
		return nil, nil, err
	}
	svc.StartReconcile()
	return svc, func() error {
		err := stopProxy()
		svc.Close()
		worker.Close()
		return err
	}, nil
}

func startCLIProxy(ctx context.Context, cfg config.Config, svc *cliaccounts.Service, key *serverkey.Key, mode cliaccounts.Mode) (func() error, error) {
	shared := cliaccounts.Shared{Key: key, Egress: egressOf(cfg).Workspace}
	listen := cfg.CLIProxyListen
	if listen == "" && mode != cliaccounts.Container {
		listen = "127.0.0.1:0"
	}
	if listen == "" {
		svc.SetShared(shared)
		slog.Info("no proxy for shared CLI accounts (-cli-proxy-listen, -cli-proxy-url): turns on them are refused")
		return func() error { return nil }, nil
	}
	inflight := drain.New()
	srv := &http.Server{Handler: inflight.Handler(svc.ProxyHandler()), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	stop := func() error { return inflight.Shutdown(srv, proxyGrace, handlerWait) }
	if path, ok := strings.CutPrefix(listen, "unix:"); ok {
		shared.ProxyURL = cfg.CLIProxyURL
		svc.SetShared(shared)
		stopped := make(chan struct{})
		go serveProxySocket(ctx, srv, path, stopped)
		var once sync.Once
		var stopErr error
		return func() error {
			once.Do(func() {
				close(stopped)
				stopErr = stop()
			})
			return stopErr
		}, nil
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", listen)
	if err != nil {
		return nil, fmt.Errorf("the shared CLI accounts' proxy: %w", err)
	}
	shared.ProxyURL = cfg.CLIProxyURL
	if shared.ProxyURL == "" {
		if mode == cliaccounts.Container {
			_ = ln.Close()
			return nil, errors.New("config: with -cli-workers container, -cli-proxy-listen needs -cli-proxy-url, the proxy's address as the worker reaches it")
		}
		addr := ln.Addr().(*net.TCPAddr)
		host := addr.IP.String()
		if addr.IP.IsUnspecified() {
			host = "127.0.0.1"
		}
		shared.ProxyURL = "http://" + net.JoinHostPort(host, strconv.Itoa(addr.Port))
	}
	svc.SetShared(shared)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("the shared CLI accounts' proxy stopped", "err", err)
		}
	}()
	slog.Info("proxy for shared CLI accounts listening", "addr", ln.Addr().String(), "url", shared.ProxyURL)
	return stop, nil
}

func serveProxySocket(ctx context.Context, srv *http.Server, path string, stopped <-chan struct{}) {
	var last string
	var lastAt time.Time
	for {
		ln, err := listenProxySocket(ctx, path)
		if err == nil {
			slog.Info("proxy for shared CLI accounts listening", "socket", path)
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("the shared CLI accounts' proxy stopped", "err", err)
			}
			return
		}
		if err.Error() != last || time.Since(lastAt) >= time.Minute {
			if errors.Is(err, os.ErrNotExist) {
				slog.Info("the shared CLI accounts' proxy waits for the CLI worker to make its socket's directory", "socket", path)
			} else {
				slog.Error("the shared CLI accounts' proxy can't listen: turns on shared accounts fail until it can", "socket", path, "err", err)
			}
			last, lastAt = err.Error(), time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-stopped:
			return
		case <-time.After(time.Second):
		}
	}
}

func listenProxySocket(ctx context.Context, path string) (net.Listener, error) {
	if err := os.Chmod(filepath.Dir(path), 0o711); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode().Type() != os.ModeSocket {
			return nil, fmt.Errorf("%s exists and isn't a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

func enableCLITools(cfg config.Config, cli *cliaccounts.Service, tools *agenttools.Service) {
	if cli.Mode() == "off" {
		return
	}
	var readOnly []string
	for _, d := range agenttools.Definitions() {
		if !cfg.Browser && d.ConversationOnly {
			continue
		}
		if d.ReadOnly || d.Name == "browser_help" {
			readOnly = append(readOnly, d.Name)
		}
	}
	byClass := map[string][]string{}
	for _, class := range agentpolicy.ApprovableClasses() {
		byClass[class] = agenttools.ApprovalAsked(agenttools.Class(class), cfg.Browser)
	}
	cli.SetTools(cliaccounts.Tools{
		Handler:  mcpserver.ForTurns(version, cli.ToolsCaller, tools, cfg.Browser),
		ReadOnly: readOnly,
		ByClass:  byClass,
	})
	if !cli.ToolsReachable() {
		slog.Warn("CLI turns get no taskto tools: the per-turn proxy has no listener (-cli-proxy-listen, -cli-proxy-url)")
	}
}

func toolsSocket(tools *agenttools.Service, cli *cliaccounts.Service, models http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/tools/", tools)
	mux.Handle("/approvals/", tools)
	mux.Handle(agenttools.MemoryPath, http.HandlerFunc(tools.ServeMemory))
	mux.Handle(computermodels.Path, models)
	if cli.Mode() != "off" {
		mux.Handle("/cli/", cli.TurnRoutes(tools.AuthorizeCLI))
	}
	return mux
}

func cliFileLimits(cfg config.Config) cliworker.FileLimits {
	lim := cliworker.DefaultFileLimits()
	if cfg.CLIFilesMax > 0 {
		lim.Files = cfg.CLIFilesMax
	}
	if cfg.CLIFilesBytes > 0 {
		lim.Bytes = cfg.CLIFilesBytes
	}
	if cfg.CLIFilesFile > 0 {
		lim.File = cfg.CLIFilesFile
	}
	if cfg.CLIFilesSeconds > 0 {
		lim.Seconds = cfg.CLIFilesSeconds
	}
	lim.File = min(lim.File, lim.Bytes)
	return lim
}

func defaultCLIWorkers(problems []string) string {
	if len(problems) > 0 {
		slog.Warn("cli workers stay off: this server could act as root, or that could not be ruled out, so its coding agents can't run beside it; run the CLI worker container instead (docs/cli-workers.md)",
			"problems", strings.Join(problems, "; "))
		return "off"
	}
	return "local"
}
