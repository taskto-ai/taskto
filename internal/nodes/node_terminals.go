//go:build linux || darwin || windows

package nodes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodeterminals"
	"taskto.ai/taskto/internal/shellterm"
)

type NodeTerminalsFactory func(cliowner.Account, pairingMark) (*nodeterminals.Terminals, error)

type NodeTerminalsConfig struct {
	State  *NodeState
	Report func(string)

	adjust func(*nodeterminals.Config, *shellterm.Config)
}

func NodeTerminalsOn(state nodeStateDir) (bool, error) {
	settings, err := peekNodeSettings(state)
	return settings.Terminals, err
}

func SetNodeTerminals(state nodeStateDir, on bool) error {
	return changeNodeSettings(state, func(settings *NodeSettings) error {
		settings.Terminals, settings.Shell = on, ""
		return nil
	})
}

func (c NodeTerminalsConfig) records() string { return filepath.Join(c.State.Path, "terminals") }

func (c NodeTerminalsConfig) report(message string) {
	if c.Report != nil {
		c.Report(message)
	}
}

func (c NodeTerminalsConfig) Sweep() {
	if err := shellterm.Sweep(c.records()); err != nil {
		c.report("a terminal of an earlier run could not be ended; the next start tries again")
	}
}

func NewNodeTerminalsFactory(c NodeTerminalsConfig) NodeTerminalsFactory {
	return c.build
}

func (c NodeTerminalsConfig) build(account cliowner.Account, mark pairingMark) (*nodeterminals.Terminals, error) {
	if err := adoptPairing(c.State.dir(), mark); err != nil {
		return nil, fmt.Errorf("check the switch against the pairing: %w", err)
	}
	person, err := shellterm.LookupAccount(context.Background())
	if err != nil {
		return nil, err
	}
	shells, err := c.engineConfig(person)
	if err != nil {
		return nil, err
	}
	routes := nodeterminals.Config{
		Account: account,
		On:      func() (bool, error) { return NodeTerminalsOn(c.State.dir()) },
		Open:    startingFolder(c.State.folders(), person),
		Paused:  PauseSwitch(c.State),
	}
	if c.adjust != nil {
		c.adjust(&routes, &shells)
	}
	if routes.Engine, err = shellterm.New(shells); err != nil {
		return nil, err
	}
	return nodeterminals.New(routes)
}

func startingFolder(source nodefolders.Source, person shellterm.Account) func(string) (*shellterm.Folder, error) {
	return func(name string) (*shellterm.Folder, error) {
		if name == nodeterminals.Home {
			return shellterm.OpenHome(person)
		}
		folders, err := source.Folders()
		if err != nil {
			return nil, err
		}
		for _, folder := range folders {
			if folder.ID == name {
				return shellterm.OpenFolder(folder.Path, func(root *os.Root) error { return source.Guard().Admit(root, folder) })
			}
		}
		return nil, shellterm.ErrFolderGone
	}
}

func (f NodeTerminalsFactory) start(account cliowner.Account, mark pairingMark) *nodeterminals.Terminals {
	if f == nil || !account.Valid() {
		return nil
	}
	terminals, err := f(account, mark)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "taskto node: terminals are not available:", err)
		return nil
	}
	return terminals
}
