package nodes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
)

type NodeOptions struct {
	Program string
	Codex   string
	Grok    string
	Sweep   func() error
	Idle    *IdleProbe

	Terminals NodeTerminalsFactory
	Models    NodeModelsFactory
	Hold      nodeactivity.Holding

	Chrome      string
	AllowLAN    bool
	TunnelGrace time.Duration
	Awake       *Awake

	activity *activityBoard
	state    *NodeState
	allowed  func() error
}

func NewNodeOptions(state *NodeState) NodeOptions {
	report := func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) }
	terminals := NodeTerminalsConfig{State: state, Report: report}
	settings, err := LoadNodeSettings(state)
	if err != nil {
		report("the settings can't be read, so this computer is paused; the ones that apply at start are read when it next starts")
	}
	return NodeOptions{
		Program: findCLI("claude"),
		Codex:   findCLI("codex"),
		Grok:    findCLI("grok"),
		Sweep: func() error {
			terminals.Sweep()
			return sweepTurnTemps(state)
		},
		Terminals: NewNodeTerminalsFactory(terminals),
		Models:    NewNodeModelsFactory(state),
		Hold:      WorkSwitch(state),

		Chrome:      settings.Browser.Chrome,
		AllowLAN:    settings.Browser.AllowLAN,
		TunnelGrace: time.Duration(settings.CLI.TunnelGrace) * time.Minute,
		Awake:       NewAwake(!settings.CLI.KeepAwakeOff, report),

		state: state,
	}
}

func findCLI(name string) string {
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return ""
	}
	path := filepath.Join(profile, ".local", "bin", name+".exe")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}

type pinnedLink struct {
	net.Conn
	head io.Reader
}

func (l *pinnedLink) Read(p []byte) (int, error) {
	if l.head != nil {
		n, err := l.head.Read(p)
		if err == io.EOF {
			l.head = nil
			err = nil
		}
		if n > 0 || err != nil {
			return n, err
		}
	}
	return l.Conn.Read(p)
}

func (o NodeOptions) serve(ctx context.Context, link net.Conn, account cliowner.Account, mark pairingMark) error {
	if o.state == nil {
		_ = link.Close()
		return errors.New("the node has no state directory")
	}
	s, err := nodeSession(o.state.root, o.state.owner)
	if err != nil {
		_ = link.Close()
		return err
	}
	defer func() { _ = s.lock.Close() }()
	s.operations = &cliworker.WindowsNode{Program: o.Program, Codex: o.Codex, Grok: o.Grok, Refuse: o.Hold, Grace: o.TunnelGrace, Hold: o.Awake.Hold}
	s.browser, s.chrome, s.allowLAN, s.awake = true, o.Chrome, o.AllowLAN, o.Awake
	s.allowed = o.allowed
	s.idle = o.Idle
	s.terminals, s.models = o.Terminals, o.Models
	s.hold, s.activity = o.Hold, o.activity
	return s.serve(ctx, &pinnedLink{Conn: link, head: bytes.NewReader(encodePinFrame(account, mark))}, "unknown")
}

func sweepTurnTemps(state *NodeState) error {
	policy := state.policy()
	work := filepath.Join(state.Path, "work")
	accounts, err := os.ReadDir(work)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, account := range accounts {
		temp := filepath.Join(work, account.Name(), "tmp")
		if policy.CheckDir(temp) != nil {
			continue
		}
		leftovers, err := os.ReadDir(temp)
		if err != nil {
			return err
		}
		for _, leftover := range leftovers {
			if err := os.RemoveAll(filepath.Join(temp, leftover.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
