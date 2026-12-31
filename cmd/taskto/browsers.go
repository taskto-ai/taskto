package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
)

func startBrowsers(cfg config.Config, cli *cliaccounts.Service, sqlDB *sql.DB, computers agentbrowser.Computers, routes agentbrowser.Routes) (*agentbrowser.Service, purgeBrowsers, func()) {
	svc, purge, stop := newBrowsers(cfg, cli, sqlDB, routes)
	if computers != nil {
		svc.WithNodes(computers)
	}
	return svc, purge, stop
}

func newBrowsers(cfg config.Config, cli *cliaccounts.Service, sqlDB *sql.DB, routes agentbrowser.Routes) (*agentbrowser.Service, purgeBrowsers, func()) {
	container := cli.Mode() == string(cliaccounts.Container)
	if !cfg.Browser {
		if container {
			return agentbrowser.New(nil, nil, cli.Account), purgeBrowsers{browser.NewRemote(cfg.CLIWorkerSocket), cli}, func() {}
		}
		return agentbrowser.New(nil, nil, cli.Account), purgeBrowsers{}, func() {}
	}
	if container {
		slog.Info("agent browser on, in the CLI worker")
		remote := browser.NewRemote(cfg.CLIWorkerSocket)
		remote.SetOwn(browser.PublicAddress(cfg.PublicURL, cfg.SignInHostList()...))
		return withBrowserRoutes(agentbrowser.New(remote, browserUsable(cli), cli.Account), sqlDB, routes), purgeBrowsers{remote, cli}, func() {}
	}
	bins := browser.FindBins(cfg.BrowserChromium)
	host := &browser.LocalHost{
		Root: filepath.Join(cfg.DataDir, "cli"),
		Bins: bins,
		Path: os.Getenv("PATH"),
	}
	if cli.Mode() != "off" {
		host.Home, host.Found = cli.LocalHome, cli.LocalHomeFound
	}
	m := browser.NewManager(browser.Config{Host: host})
	m.SetOwn(ownAddresses(cfg))
	slog.Info("agent browser on, in this process", "personal", m.Available(browser.Personal), "testing", m.Available(browser.Testing))
	if !m.Available(browser.Testing) {
		slog.Warn("agent browser: no Chromium found (chromium on the PATH, or -browser-chromium)")
	}
	return withBrowserRoutes(agentbrowser.New(m, browserUsable(cli), cli.Account), sqlDB, routes), purgeBrowsers{m, cli}, m.Close
}

func withBrowserRoutes(s *agentbrowser.Service, sqlDB *sql.DB, routes agentbrowser.Routes) *agentbrowser.Service {
	if routes != nil {
		return s.WithRoutes(routes)
	}
	return s.WithSavedRoutesGuard(sqlDB)
}

func ownAddresses(cfg config.Config) browser.Own {
	own := browser.PublicAddress(cfg.PublicURL, cfg.SignInHostList()...)
	_, name, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return own
	}
	if port, err := net.DefaultResolver.LookupPort(context.Background(), "tcp", name); err == nil && port > 0 {
		own = append(own, browser.LocalAddresses(strconv.Itoa(port))...)
	}
	return own
}

type purgeBrowsers struct {
	b   browser.Browsers
	cli *cliaccounts.Service
}

func (p purgeBrowsers) Forget(ctx context.Context, user int64) error {
	if p.b == nil {
		return nil
	}
	inst, err := p.cli.Installation(ctx)
	if err != nil {
		return err
	}
	a := cliowner.Account{User: user, Boot: p.cli.Boot(), Installation: inst}
	if id, ok := cliowner.From(ctx); ok {
		a.Identity = id
	} else if found, err := p.cli.Account(ctx, user); err == nil {
		a = found
	} else if !errors.Is(err, cliworker.ErrForgotten) {
		return err
	}
	return p.b.Forget(ctx, a)
}

func browserUsable(cli *cliaccounts.Service) func(context.Context, int64) error {
	return func(ctx context.Context, _ int64) error { return cli.Usable(ctx) }
}
