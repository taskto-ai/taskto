//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodefolders"
)

const nodeStopLimit = 10 * time.Second

var errNodeBrowserHost = errors.New("--chrome and --allow-lan need a build that has the desktop browser")

type NodeBrowserSpec struct {
	Host   *browser.DesktopHost
	Filter browser.FilterConfig
}

type NodeBrowserFactory func(NodeBrowserSpec) (browser.Browsers, func(), error)

type NodeOptions struct {
	Account  cliowner.Account
	State    string
	Chrome   string
	AllowLAN bool

	WorkDir         string
	AllowUnprompted bool
	UnpromptedGiven bool
	TunnelGrace     time.Duration

	Folders   nodefolders.Source
	Terminals NodeTerminalsFactory
	Models    NodeModelsFactory
	Browsers  NodeBrowserFactory
	Display   func() ([]string, error)
	Turns     http.Handler
	Link      func(*NodeLink)
	Health    func(context.Context) cliworker.NodeHealth
	CLI       NodeCLIFactory
	Sweep     func() error
	Idle      *IdleProbe
	Hold      nodeactivity.Holding

	HomeState *os.Root
	StateRoot *os.Root

	attach       func(*NodeLink)
	watchSignals bool
	stopLimit    time.Duration
	linkLimits   linkLimits
	terminals    http.Handler
	models       http.Handler
	pairing      pairingMark
	activity     *activityBoard
	halt         *workHalt
}

func (o NodeOptions) serve(ctx context.Context, link net.Conn) error {
	if o.watchSignals {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
		defer stop()
	}
	if o.activity == nil {
		o.activity = &activityBoard{}
	}
	home, err := o.homeConnection()
	if err != nil {
		_ = link.Close()
		return err
	}
	if o.CLI != nil && o.Account.Valid() {
		cli, err := o.CLI(o.Account)
		if err != nil {
			_ = link.Close()
			return err
		}
		defer cli.Close()
		o.Turns, o.Health, o.attach = cli.Handler, cli.Health, cli.Attach
		o.activity.set("turns", cli.activity)
		o.activity.endWith(cli.End)
		if o.halt != nil {
			o.halt.set(cli.Halt)
		}
		if o.Idle != nil && cli.Quiesce != nil {
			o.Idle.Set(cli.Quiesce)
		}
	}
	if terminals := o.startTerminals(); terminals != nil {
		defer terminals.Close()
		o.useTerminals(terminals)
		o.activity.set("terminals", terminals.Activity)
	}
	if models := o.Models.start(o.Account, o.pairing); models != nil {
		defer models.Close()
		o.models = models.Handler()
		o.attach = watchModels(models, o.attach, o.activity, o.Idle)
	}
	mounts, err := o.workerMounts()
	if err != nil {
		_ = link.Close()
		return err
	}
	if o.Browsers == nil || !o.Account.Valid() {
		if o.Chrome != "" || o.AllowLAN {
			_ = link.Close()
			return errNodeBrowserHost
		}
		return o.serveTunnels(ctx, link, o.workerAPI(home, mounts), nil)
	}
	display := o.Display
	if display == nil {
		display = DiscoverDisplay
	}
	found := sync.OnceValues(func() (string, string) {
		if o.Chrome != "" {
			return o.Chrome, ""
		}
		chrome, err := browser.FindChrome("", os.Getenv("PATH"))
		return chrome, browser.ChromeDetail(err)
	})
	host := &browser.DesktopHost{State: o.State, StateRoot: o.StateRoot, Chrome: o.Chrome, Display: display, Filtered: true}
	if o.Chrome == "" {
		host.Locate = func() string { chrome, _ := found(); return chrome }
	}
	b, stop, err := o.Browsers(NodeBrowserSpec{Host: host, Filter: browser.FilterConfig{AllowLAN: o.AllowLAN}})
	if err != nil {
		_ = link.Close()
		return err
	}
	limit := o.stopLimit
	if limit == 0 {
		limit = nodeStopLimit
	}
	cleanup := sync.OnceFunc(func() { runStopHook(stop, time.After(limit)) })
	defer cleanup()
	handler, err := browser.NewNodeHandler(b, o.Account, nodeReason(b, display), browser.WithChromeDetail(func(context.Context, browser.Kind) string { _, detail := found(); return detail }), browser.WithHold(o.Hold), browser.WithActivity(o.activity.watchBrowser))
	if err != nil {
		_ = link.Close()
		return err
	}
	return o.serveTunnels(ctx, link, o.workerAPI(home, append(mounts, func(mux *http.ServeMux) { mux.Handle("/browser/", handler) })), cleanup)
}

func (o NodeOptions) workerMounts() ([]nodeMount, error) {
	mounts := o.turnMounts()
	if o.terminals != nil {
		mounts = append(mounts, func(mux *http.ServeMux) {
			mux.Handle("/terminals", o.terminals)
			mux.Handle("/terminals/", o.terminals)
		})
	}
	if o.models != nil {
		mounts = append(mounts, func(mux *http.ServeMux) { mux.Handle("/models/", o.models) })
	}
	if o.activity != nil {
		mounts = append(mounts, o.activity.mount(o.Account, o.Hold))
	}
	if o.Folders == nil || !o.Account.Valid() {
		return mounts, nil
	}
	handler, err := nodefolders.NewNodeHandler(o.Folders, o.Account, nodefolders.WithHold(o.Hold))
	if err != nil {
		return nil, err
	}
	return append(mounts, func(mux *http.ServeMux) { mux.Handle("/folders/", o.activity.watchFiles(handler)) }), nil
}

func (o NodeOptions) turnMounts() []nodeMount {
	if o.Turns == nil {
		return []nodeMount{graceMount(o.TunnelGrace)}
	}
	return []nodeMount{graceMount(o.TunnelGrace), func(mux *http.ServeMux) {
		for _, path := range []string{"/turns", "/turns/", "/jobs", "/jobs/", "/permissions", "/permissions/", "/logins", "/logins/", "/status", "/status/", "/logout"} {
			mux.Handle(path, o.Turns)
		}
		mux.Handle("/files/", o.activity.watchFiles(o.Turns))
	}}
}

func (o NodeOptions) serveTunnels(ctx context.Context, link net.Conn, handler http.Handler, cleanup func()) error {
	hook := o.Link
	if cleanup != nil {
		hook = func(l *NodeLink) {
			go func() {
				select {
				case <-l.Stopped():
					cleanup()
				case <-l.Done():
				}
			}()
			if o.Link != nil {
				o.Link(l)
			}
		}
	}
	return serveNodeTunnelsWith(ctx, link, handler, o.attach, hook, o.linkLimits)
}

func nodeReason(b browser.Browsers, display func() ([]string, error)) func(context.Context, browser.Kind) string {
	return func(ctx context.Context, kind browser.Kind) string {
		if kind == browser.Testing || !b.Availability(ctx)[browser.Testing] {
			return "no_chrome"
		}
		if _, err := display(); err != nil {
			return "no_display"
		}
		return ""
	}
}

func runStopHook(stop func(), wait <-chan time.Time) {
	if stop == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		stop()
		close(done)
	}()
	select {
	case <-done:
	case <-wait:
	}
}
