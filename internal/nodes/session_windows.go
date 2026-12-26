package nodes

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsec"
)

type windowsSession struct {
	operations *cliworker.WindowsNode
	browser    bool
	chrome     string
	allowLAN   bool
	awake      *Awake
	allowed    func() error
	idle       *IdleProbe
	terminals  NodeTerminalsFactory
	paused     func() bool
	activity   *activityBoard
	dir        string
	policy     winsec.Private
	lock       *os.File
	mu         sync.Mutex
}

func nodeSession(root string, owner *windows.SID) (*windowsSession, error) {
	if err := winsec.CheckOwnedDir(root, owner); err != nil {
		return nil, err
	}
	p := winsec.Private{Owner: owner}
	dir := root
	for _, part := range []string{"taskto", "node", "logs"} {
		dir = filepath.Join(dir, part)
		if err := p.EnsureDir(dir); err != nil {
			return nil, err
		}
	}
	lock, err := p.Lock(filepath.Dir(dir), "session.lock")
	if err != nil {
		return nil, err
	}
	return &windowsSession{dir: dir, policy: p, lock: lock}, nil
}

func RunWindowsNode(ctx context.Context, name, previous string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	token := windows.GetCurrentProcessToken()
	if err := privcheck.CheckNode(token); err != nil {
		return err
	}
	gate, err := winpipe.LocalGate(name, previous)
	if err != nil {
		return winpipe.ErrPeer
	}
	owner, err := winsec.UserSID(token)
	if err != nil || owner.Equals(gate.SID) {
		return winpipe.ErrPeer
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return err
	}
	s, err := nodeSession(root, owner)
	if err != nil {
		return err
	}
	defer s.lock.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	peer, err := winpipe.Dial(name, gate)
	if err != nil {
		return err
	}
	if err := exchangeWindowsVersion(peer, NodeVersion, false); err != nil {
		_ = peer.Close()
		return err
	}
	s.operations = &cliworker.WindowsNode{}
	return s.serve(ctx, peer, previous)
}

type sessionPoster struct {
	link   *NodeLink
	record func(string) error
}

func (p sessionPoster) PostMCP(ctx context.Context, token, approval string, message []byte) (RelayReply, error) {
	if ctx.Err() != nil || p.record("tool-request") != nil {
		return RelayReply{}, ErrLinkClosed
	}
	return p.link.PostMCP(ctx, token, approval, message)
}

func (s *windowsSession) serve(ctx context.Context, peer net.Conn, previous string) error {
	defer peer.Close()
	if previous != "unknown" && previous != "gone" {
		return errTunnelProtocol
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = peer.Close() })
	defer closeOnCancel()
	account, mark, err := readPinFrame(peer, pinCompleteWithin)
	if err != nil {
		return err
	}
	if err := s.record("started"); err != nil {
		return err
	}
	defer func() { _ = s.record("ended") }()
	if s.activity == nil {
		s.activity = &activityBoard{}
	}
	var attach func(*NodeLink)
	mounts := []nodeMount{s.activity.mount(account, s.paused)}
	var worker *cliworker.Worker
	if s.operations != nil {
		cfg := *s.operations
		cfg.State = filepath.Dir(s.dir)
		cfg.Abort = cancel
		cfg.Record = func(event string) error {
			err := s.record(event)
			if err != nil {
				cancel()
			}
			return err
		}
		var relay *ToolRelay
		if cfg.Program != "" || cfg.Codex != "" || cfg.Grok != "" {
			relay, err = NewToolRelay()
			if err != nil {
				return err
			}
			defer relay.Close()
			cfg.Relay = relay
		}
		jobs, err := newWindowsJobs(cfg.State, s.awake == nil || s.awake.Enabled())
		if err != nil {
			return err
		}
		cfg.Jobs = jobs
		var handler http.Handler
		worker, handler, err = cfg.Open(account)
		if err != nil {
			return err
		}
		defer worker.Close()
		if s.idle != nil {
			s.idle.Set(worker.Quiesce)
		}
		s.activity.set("turns", func() []nodeactivity.Item { return worker.Activity(account.User) })
		mounts = append(mounts, graceMount(cfg.Grace), func(mux *http.ServeMux) {
			for _, path := range []string{"/turns", "/turns/", "/jobs", "/jobs/", "/permissions", "/permissions/answer", "/logins", "/logins/", "/status/", "/logout", "/files/"} {
				mux.Handle(path, handler)
			}
		})
		var watching sync.WaitGroup
		defer watching.Wait()
		watchCtx, endWatch := context.WithCancel(ctx)
		defer endWatch()
		attach = func(link *NodeLink) {
			if relay != nil {
				relay.Use(sessionPoster{link, cfg.Record})
			}
			watching.Go(func() { _ = worker.WatchTunnel(watchCtx, link) })
		}
	}
	if account.Valid() {
		folders, err := nodefolders.NewNodeHandler(NewFolderSource(&NodeState{Path: filepath.Dir(s.dir), owner: s.policy.Owner}), account, nodefolders.WithPause(s.paused))
		if err != nil {
			return err
		}
		mounts = append(mounts, func(mux *http.ServeMux) { mux.Handle("/folders/", folders) })
	}
	if terminals := s.terminals.start(account, mark); terminals != nil {
		defer terminals.Close()
		mounts = append(mounts, func(mux *http.ServeMux) {
			mux.Handle("/terminals", terminals.Handler())
			mux.Handle("/terminals/", terminals.Handler())
		})
		others := attach
		attach = func(link *NodeLink) {
			if others != nil {
				others(link)
			}
			terminals.Watch(link)
		}
		s.activity.set("terminals", terminals.Activity)
		if s.idle != nil {
			s.idle.Add(terminals.Quiesce)
		}
	}
	api := nodeWorkerAPI(func(context.Context) cliworker.NodeHealth {
		clis := map[cliworker.CLI]cliworker.NodeCLI{}
		for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok} {
			if worker != nil && worker.Available(cli) {
				clis[cli] = cliworker.NodeCLI{Found: true}
			}
		}
		return cliworker.NodeHealth{Previous: previous, Boot: processBoot, CLIs: clis}
	}, mounts...)
	handler := requireIdentity(account, api)
	closeBrowser := func() {}
	if s.browser {
		allowed := s.allowed
		if allowed == nil {
			allowed = func() error { return privcheck.CheckNode(windows.GetCurrentProcessToken()) }
		}
		var ended func()
		checked := func() error {
			err := allowed()
			if err != nil && ended != nil {
				cancel()
				go ended()
			}
			return err
		}
		var browserHandler http.Handler
		browserHandler, closeBrowser, err = newWindowsBrowserAPI(account, filepath.Dir(s.dir), s.chrome, nil, api, checked, browser.WithFilter(browser.FilterConfig{AllowLAN: s.allowLAN}), browser.WithPause(s.paused), browser.WithActivity(s.activity.watchBrowser))
		if err != nil {
			return err
		}
		ended = closeBrowser
		defer closeBrowser()
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/browser/") && checked() != nil {
				writeNodeNotFound(w, r)
				return
			}
			browserHandler.ServeHTTP(w, r)
		})
	}
	watch := func(link *NodeLink) {
		var seen uint64
		for {
			changed := link.Changed()
			up, seq := link.State()
			if seq != seen {
				event := "offline"
				if up {
					event = "online"
				}
				if s.record(event) != nil {
					cancel()
					return
				}
				seen = seq
			}
			select {
			case <-changed:
			case <-link.Stopped():
				_ = s.record("revoked")
				closeBrowser()
				return
			case <-link.Done():
				return
			case <-ctx.Done():
				return
			}
		}
	}
	return serveNodeTunnelsWith(ctx, peer, handler, attach, watch, linkLimits{})
}

const sessionLogLimit = 256 << 10

func (s *windowsSession) record(event string) error {
	switch event {
	case "started", "online", "offline", "revoked", "ended",
		"login-start", "login-finished", "login-failed", "login-stopped",
		"turn-start", "turn-finished", "turn-failed", "turn-stopped", "tool-request",
		"ask-edit", "ask-read", "ask-web", "ask-command", "ask-other",
		"permission-allowed", "permission-denied",
		"files-put", "files-collect", "files-remove", "files-failed":
	default:
		return winsec.ErrWrite
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	const file = "session.log"
	var data []byte
	var f *os.File
	err := winsec.WaitShared(func() (err error) {
		f, err = s.policy.Open(s.dir, file)
		return err
	})
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(f, sessionLogLimit))
		if closeErr := f.Close(); err != nil || closeErr != nil {
			return winsec.ErrWrite
		}
	} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return err
	}
	line := time.Now().UTC().Format(time.RFC3339) + " " + event + "\n"
	if len(data)+len(line) > sessionLogLimit {
		if err := s.replace("session.old", data); err != nil {
			return err
		}
		data = nil
	}
	return s.replace(file, append(data, line...))
}

func (s *windowsSession) replace(name string, data []byte) error {
	return winsec.WaitShared(func() error { return s.policy.Replace(s.dir, name, data) })
}
