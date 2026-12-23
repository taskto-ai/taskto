//go:build unix

package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"taskto.ai/taskto/internal/cliowner"
)

var (
	ErrConnectFirst     = errors.New("this computer has no coding agent account stored yet: connect it first in taskto, Settings, Coding agents")
	ErrManyAccounts     = errors.New("this computer stores the coding agents of more than one taskto account: sign in from taskto, Settings, Coding agents")
	ErrSignInAsRoot     = errors.New("a coding agent never signs in as root: run this as yourself")
	ErrSignInCLI        = errors.New("the coding agent must be claude, codex or grok")
	ErrSignInNumber     = fmt.Errorf("the account must be a number from 1 to %d", MaxSignInAccount)
	ErrSignInUnfinished = errors.New("the coding agent's sign-in did not finish")
)

const MaxSignInAccount = 9

var signInUID = os.Geteuid

var termPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+._-]{0,63}$`)

type NodeSignIn struct {
	State  string
	Path   string
	Bin    string
	CLI    CLI
	Number int
	Term   string
	Stdin  *os.File
	Stdout *os.File
	Stderr *os.File
}

func (s NodeSignIn) Check() error {
	switch {
	case signInUID() == 0:
		return ErrSignInAsRoot
	case !s.CLI.OnComputer():
		return ErrSignInCLI
	case s.Number < 1 || s.Number > MaxSignInAccount:
		return ErrSignInNumber
	}
	return nil
}

func (s NodeSignIn) slot() Slot {
	if s.Number == 1 {
		return ""
	}
	return Slot(fmt.Sprint(s.Number))
}

func (s NodeSignIn) Run() error {
	if err := s.Check(); err != nil {
		return err
	}
	home, err := storedHome(s.State)
	if err != nil {
		return err
	}
	unlock, err := lockLogin(s.State, s.CLI, s.slot())
	if err != nil {
		return err
	}
	defer unlock()
	dirs, err := nodeLayout(s.State).EnsureSlot(home, s.CLI, s.slot())
	if err != nil {
		return err
	}
	return s.exec(dirs)
}

func (s NodeSignIn) exec(dirs Dirs) error {
	cmd := exec.CommandContext(context.Background(), s.Bin, loginCommand(s.CLI)...)
	cmd.Dir = dirs.Home
	cmd.Env = env(s.CLI, s.slot(), dirs, s.Path, Overrides{}, nil, nil, Ask)
	if termPattern.MatchString(s.Term) {
		cmd.Env = append(cmd.Env, "TERM="+s.Term)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.Stdin, s.Stdout, s.Stderr
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	if err := startWithoutNewPrivileges(cmd); err != nil {
		return err
	}
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		for {
			select {
			case got := <-signals:
				if got != syscall.SIGINT {
					_ = cmd.Process.Signal(got)
				}
			case <-ended:
				return
			}
		}
	}()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%w: %w", ErrSignInUnfinished, err)
	}
	return nil
}

func startWithoutNewPrivileges(cmd *exec.Cmd) error {
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := noNewPrivs(); err != nil {
			started <- fmt.Errorf("setting no_new_privs: %w", err)
			return
		}
		started <- cmd.Start()
	}()
	return <-started
}

func nodeLayout(state string) Layout { return Layout{Root: filepath.Join(state, "cli")} }

func storedHome(state string) (int64, error) {
	dir := filepath.Join(nodeLayout(state).Root, ".worker", "accounts")
	names, err := storedIdentities(state, dir)
	if err != nil {
		return 0, err
	}
	home := int64(0)
	for _, name := range names {
		raw, err := readStored(dir, name+".json")
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var r accountRecord
		if err != nil || json.Unmarshal(raw, &r) != nil || (!r.Retired && (r.Home < firstHome || r.Home >= maxHome)) {
			return 0, ErrNodeState
		}
		switch {
		case r.Retired:
		case home != 0:
			return 0, ErrManyAccounts
		default:
			home = r.Home
		}
	}
	if home == 0 {
		return 0, ErrConnectFirst
	}
	return home, nil
}

func readStored(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(name)
}

func storedIdentities(state, dir string) ([]string, error) {
	raw, err := readStored(state, "identity")
	if err == nil {
		var p nodePair
		if json.Unmarshal(raw, &p) != nil || !cliowner.IsIdentity(p.Identity) {
			return nil, ErrNodeState
		}
		return []string{p.Identity}, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && cliowner.IsIdentity(name) {
			names = append(names, name)
		}
	}
	return names, nil
}
