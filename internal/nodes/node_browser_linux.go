package nodes

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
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

	Browsers NodeBrowserFactory
	Display  func() ([]string, error)
	Turns    http.Handler
	Link     func(*NodeLink)
	Health   func(context.Context) cliworker.NodeHealth
	CLI      NodeCLIFactory
	Sweep    func() error

	HomeState *os.Root
	StateRoot *os.Root

	attach       func(*NodeLink)
	watchSignals bool
	stopLimit    time.Duration
	linkLimits   linkLimits
}

func ValidNodeChrome(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return errors.New("--chrome takes an absolute, clean path")
	}
	return nil
}

func (o NodeOptions) serve(ctx context.Context, link net.Conn) error {
	if o.watchSignals {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
		defer stop()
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
	}
	if o.Browsers == nil || !o.Account.Valid() {
		if o.Chrome != "" || o.AllowLAN {
			_ = link.Close()
			return errNodeBrowserHost
		}
		return o.serveTunnels(ctx, link, requireIdentity(o.Account, home.wrap(nodeWorkerAPI(o.Health, o.turnMounts()...))), nil)
	}
	display := o.Display
	if display == nil {
		display = DiscoverDisplay
	}
	chrome, chromeDetail := o.Chrome, ""
	if chrome == "" {
		var err error
		chrome, err = browser.FindChrome("", os.Getenv("PATH"))
		chromeDetail = browser.ChromeDetail(err)
	}
	host := &browser.DesktopHost{State: o.State, StateRoot: o.StateRoot, Chrome: chrome, Display: display, Filtered: true}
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
	handler, err := browser.NewNodeHandler(b, o.Account, nodeReason(b, display), browser.WithChromeDetail(func(context.Context, browser.Kind) string { return chromeDetail }))
	if err != nil {
		_ = link.Close()
		return err
	}
	return o.serveTunnels(ctx, link, requireIdentity(o.Account, home.wrap(nodeWorkerAPI(o.Health, append(o.turnMounts(), func(mux *http.ServeMux) { mux.Handle("/browser/", handler) })...))), cleanup)
}

func (o NodeOptions) turnMounts() []nodeMount {
	if o.Turns == nil {
		return nil
	}
	return []nodeMount{func(mux *http.ServeMux) {
		for _, path := range []string{"/turns", "/turns/", "/permissions", "/permissions/", "/logins", "/logins/", "/status", "/status/", "/logout", "/files/"} {
			mux.Handle(path, o.Turns)
		}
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
