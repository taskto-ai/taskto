//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
)

type NodeCLIWorker struct {
	Handler http.Handler
	Health  func(context.Context) cliworker.NodeHealth
	Attach  func(*NodeLink)
	Close   func()
	Quiesce func() (func(), bool)
	End     func()
	Halt    func()

	activity activitySource
	worker   *cliworker.Worker
}

type NodeCLIFactory func(cliowner.Account) (NodeCLIWorker, error)

type NodeCLIConfig struct {
	State           string
	WorkDir         string
	AllowUnprompted bool
	MaxUpload       int64
	MaxStaging      int64
	Dirs            []string
	Helper          string

	TunnelGrace time.Duration
	Awake       *Awake
	JobsExe     string
	JobsScope   string
	Hold        nodeactivity.Holding

	grace time.Duration
	timer func(time.Duration) (<-chan time.Time, func())
}

func (c NodeCLIConfig) searchDirs() ([]string, error) {
	if len(c.Dirs) > 0 {
		return c.Dirs, nil
	}
	home, err := lookupHome(effectiveUID())
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return nil, errors.New("the account's home directory is not an absolute, clean path")
	}
	return nodeCLISearchDirs(home), nil
}

func (c NodeCLIConfig) workerConfig(dirs []string, relay cliworker.ToolRelay) cliworker.Config {
	workdir := c.WorkDir
	if workdir == "" {
		workdir = filepath.Join(c.State, "work")
	}
	grace := c.grace
	if grace == 0 {
		grace = c.TunnelGrace
	}
	return cliworker.Config{
		Bins:   findNodeCLIs(dirs),
		Path:   strings.Join(dirs, ":"),
		Helper: c.Helper,
		Node:   &cliworker.NodeMode{StateDir: c.State, WorkDir: workdir, AllowUnprompted: c.AllowUnprompted, Relay: relay, Trust: func(path string) string { real, _ := resolveTrustedNodeCLI(path); return real }, Grace: grace, Timer: c.timer, Hold: c.Awake.Hold, MaxUpload: c.MaxUpload, MaxStaging: c.MaxStaging, Refuse: c.Hold},
	}
}

func (c NodeCLIConfig) Sweep() error {
	dirs, err := c.searchDirs()
	if err != nil {
		return err
	}
	w, err := cliworker.New(c.workerConfig(dirs, nil))
	if err != nil {
		return err
	}
	w.Close()
	return nil
}

func NewNodeCLIFactory(c NodeCLIConfig) NodeCLIFactory {
	return func(account cliowner.Account) (NodeCLIWorker, error) { return buildNodeCLI(c, account) }
}

func buildNodeCLI(c NodeCLIConfig, account cliowner.Account) (NodeCLIWorker, error) {
	dirs, err := c.searchDirs()
	if err != nil {
		return NodeCLIWorker{}, err
	}
	relay, err := NewToolRelay()
	if err != nil {
		return NodeCLIWorker{}, err
	}
	jobs, err := c.newJobs(dirs)
	if err != nil {
		_ = relay.Close()
		return NodeCLIWorker{}, err
	}
	cfg := c.workerConfig(dirs, relay)
	cfg.Node.Jobs, cfg.Node.Paired = jobs, account
	w, err := cliworker.New(cfg)
	if err != nil {
		_ = relay.Close()
		return NodeCLIWorker{}, err
	}
	handler, err := cliworker.NewNodeHandler(w, account)
	if err != nil {
		w.Close()
		_ = relay.Close()
		return NodeCLIWorker{}, err
	}
	var watching sync.WaitGroup
	return NodeCLIWorker{
		Handler: handler,
		Health: func(context.Context) cliworker.NodeHealth {
			health, err := w.NodeHealth()
			if err != nil {
				return cliworker.NodeHealth{}
			}
			return health
		},
		Attach: func(link *NodeLink) {
			relay.Use(link)
			watching.Go(func() { watchNodeLink(w, link) })
		},
		Close: func() {
			watching.Wait()
			w.Close()
			_ = relay.Close()
		},
		Quiesce:  w.Quiesce,
		End:      w.EndTurns,
		Halt:     w.HaltWork,
		activity: func() []nodeactivity.Item { return w.Activity(account.User) },
		worker:   w,
	}, nil
}

func watchNodeLink(w *cliworker.Worker, link *NodeLink) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-link.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	_ = w.WatchTunnel(ctx, link)
}

func findNodeCLIs(dirs []string) map[cliworker.CLI]string {
	found := map[cliworker.CLI]string{}
	for _, cli := range cliworker.CLIs {
		for _, dir := range dirs {
			if bin, ok := trustedNodeCLI(filepath.Join(dir, string(cli))); ok {
				found[cli] = bin
				break
			}
		}
	}
	return found
}

func trustedNodeCLI(path string) (string, bool) {
	if _, ok := resolveTrustedNodeCLI(path); !ok {
		return "", false
	}
	return path, true
}

func resolveTrustedNodeCLI(path string) (string, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || !ownedAndClosed(info) {
		return "", false
	}
	dir, err := os.Stat(filepath.Dir(real))
	if err != nil || !dir.IsDir() || !ownedAndClosed(dir) {
		return "", false
	}
	return real, true
}

func ownedAndClosed(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == 0 || int(stat.Uid) == effectiveUID()) && info.Mode().Perm()&0o022 == 0
}
