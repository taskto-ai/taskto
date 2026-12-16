//go:build linux || darwin

package main

import (
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/nodes"
)

const nodeBrowserStopGrace = 2 * time.Second

func withNodeBrowser(opts nodes.NodeOptions, state *nodes.NodeState) (nodes.NodeOptions, error) {
	settings, err := nodes.LoadNodeBrowserSettings(state.Root)
	if err != nil {
		return opts, err
	}
	if opts.Chrome == "" {
		opts.Chrome = settings.Chrome
	}
	opts.AllowLAN = opts.AllowLAN || settings.AllowLAN
	opts.State = state.Path
	opts.StateRoot = state.Root
	opts.HomeState = state.Root
	opts.Browsers = desktopBrowsers
	return opts, nil
}

func desktopBrowsers(spec nodes.NodeBrowserSpec) (browser.Browsers, func(), error) {
	if err := spec.Host.StopLeftovers(); err != nil {
		slog.Warn("node browser: an earlier Chrome could not be stopped", "err", err)
	}
	if err := spec.Host.SweepDownloads(time.Now()); err != nil {
		slog.Warn("node browser: old downloads could not be removed", "err", err)
	}
	m := browser.NewManager(browser.Config{Host: spec.Host, Filter: &spec.Filter, StopGrace: nodeBrowserStopGrace})
	return m, m.Close, nil
}
