package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
)

type hostStart struct {
	ssoProviders []auth.SSOProvider
	ssoSecretEnv []string
	mailPassword string
}

func prepareHost(ctx context.Context, cfg *config.Config, getenv func(string) string, unsetenv func(string) error) (hostStart, error) {
	if err := cfg.ResolveCLIWorkers(func() string { return defaultCLIWorkers(privcheck.Process{}.Problems(ctx)) }); err != nil {
		return hostStart{}, err
	}
	if cfg.Agent || cfg.CLIWorkers == "local" || cfg.CLIWorkers == "local-unsafe" {
		what := "this server, whose user the agent sidecar and local CLI workers run as,"
		if err := privcheck.Enforce(what, privcheck.Process{}.Problems(ctx), cfg.UnsafePrivilegedAgents); err != nil {
			return hostStart{}, err
		}
	}
	var start hostStart
	var err error
	if start.ssoProviders, start.ssoSecretEnv, err = loadSSOProviders(cfg.SSOProviders, getenv, unsetenv); err != nil {
		return hostStart{}, err
	}
	scrubSMTPEnv(unsetenv)
	if start.mailPassword, err = readSMTPPasswordFile(*cfg); err != nil {
		return hostStart{}, err
	}
	return start, nil
}

type restarter struct {
	args    []string
	environ []string
	program func() (string, error)
	stop    context.CancelFunc
	asked   atomic.Bool

	host config.Config
	db   *sql.DB
	key  *serverkey.Key

	workersOn func() bool
}

func newRestarter(args, environ []string, stop context.CancelFunc) *restarter {
	return &restarter{args: args, environ: environ, program: serverProgram, stop: stop}
}

func serverProgram() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("%s is not a program", path)
	}
	return path, nil
}

func (r *restarter) bind(host config.Config, sqlDB *sql.DB, key *serverkey.Key, workersOn func() bool) {
	r.host, r.db, r.key, r.workersOn = host.Clone(), sqlDB, key, workersOn
}

func (r *restarter) getenv(name string) string {
	for _, entry := range r.environ {
		if key, value, ok := strings.Cut(entry, "="); ok && key == name {
			return value
		}
	}
	return ""
}

func (r *restarter) Check(ctx context.Context) error {
	if _, err := r.program(); err != nil {
		return &serversettings.RestartRefusal{Reason: serversettings.RestartProgram, Err: err}
	}
	next, err := config.Load(r.args[1:], r.getenv, io.Discard)
	if err != nil {
		return refusedByHost(err)
	}
	if next.Addr != r.host.Addr || next.DataDir != r.host.DataDir || anyPort(next.Addr) {
		return &serversettings.RestartRefusal{Reason: serversettings.RestartAddress,
			Err: errors.New("the listen address or the data directory would not be the ones in use")}
	}
	if _, err := prepareHost(ctx, &next, r.getenv, func(string) error { return nil }); err != nil {
		return refusedByHost(err)
	}
	if err := removalsLogOutside(next); err != nil {
		return refusedByHost(err)
	}
	settings, err := serversettings.New(r.db, r.key, next, serversettings.Options{Installs: installsOf(ctx, next, cliworker.TerminalSocket, func() bool { return true })})
	if err != nil {
		return err
	}
	if next, err = settings.Overlay(ctx); err != nil {
		return err
	}
	if err := refuseSavedPublicURL(ctx, next, settings); err != nil {
		return refusedByHost(err)
	}
	proxyIsOurs := r.workersOn() && config.SameListener(r.host.CLIProxyListen, next.CLIProxyListen)
	if next.CLIWorkers != "off" && !proxyIsOurs {
		if err := proxyCanListen(ctx, next.CLIProxyListen); err != nil {
			return refusedByHost(fmt.Errorf("the CLI workers' proxy can't listen on its address (-cli-proxy-listen): %w", err))
		}
	}
	if next.Agent {
		if err := agentFiles(next); err != nil {
			return refusedByHost(err)
		}
	}
	return nil
}

func refusedByHost(err error) error {
	return &serversettings.RestartRefusal{Reason: serversettings.RestartHostConfig, Err: err}
}

func anyPort(addr string) bool {
	_, port, err := net.SplitHostPort(addr)
	return err == nil && (port == "0" || port == "")
}

func (r *restarter) Restart() {
	r.asked.Store(true)
	r.stop()
}

func askedToStop(release context.CancelFunc, asked chan os.Signal) bool {
	release()
	signal.Stop(asked)
	select {
	case <-asked:
		return true
	default:
		return false
	}
}

func (r *restarter) startAgain() error {
	program, err := r.program()
	if err != nil {
		return fmt.Errorf("starting again: %w", err)
	}
	slog.Info("taskto starts again, as an operator asked in Server admin")
	return fmt.Errorf("starting again: %w", replaceProcess(program, r.args, r.environ))
}
