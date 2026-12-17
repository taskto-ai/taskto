package nodes

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type NodeOptions struct {
	Program string
	Sweep   func() error

	state *NodeState
}

func NewNodeOptions(state *NodeState) NodeOptions {
	return NodeOptions{
		Program: findClaude(),
		Sweep:   func() error { return sweepTurnTemps(state) },
		state:   state,
	}
}

func findClaude() string {
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return ""
	}
	path := filepath.Join(profile, ".local", "bin", "claude.exe")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}

func (o NodeOptions) serve(ctx context.Context, link net.Conn, _ cliowner.Account) error {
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
	s.operations = &cliworker.WindowsNode{Program: o.Program}
	return s.serve(ctx, link, "unknown")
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
