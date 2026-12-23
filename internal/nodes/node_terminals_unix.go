//go:build linux || darwin

package nodes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodeterminals"
	"taskto.ai/taskto/internal/shellterm"
)

type NodeTerminalsFactory func(cliowner.Account, pairingMark) (*nodeterminals.Terminals, error)

type NodeTerminalsConfig struct {
	State  *NodeState
	Report func(string)

	exe    string
	scope  *string
	adjust func(*nodeterminals.Config, *shellterm.Config)
}

const defaultLang = "C.UTF-8"

var langPattern = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

func shellLang(given string) string {
	if langPattern.MatchString(given) {
		return given
	}
	return defaultLang
}

func NodeTerminalsOn(state *os.Root) (bool, error) {
	settings, found, err := readNodeConfig(state)
	return found && settings.Terminals, err
}

func SetNodeTerminals(state *os.Root, on bool) error {
	return changeNodeSettings(state, func(settings *NodeSettings) error {
		settings.Terminals = on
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

func (c NodeTerminalsConfig) engineConfig(person shellterm.Account) (shellterm.Config, error) {
	exe := c.exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return shellterm.Config{}, err
		}
	}
	scope := scopeProgram()
	if c.scope != nil {
		scope = *c.scope
	}
	return shellterm.Config{
		Exe:     exe,
		Account: person,
		Path:    strings.Join(nodeCLISearchDirs(person.Home), string(os.PathListSeparator)),
		Lang:    shellLang(os.Getenv("LANG")),
		TempDir: filepath.Clean(os.TempDir()),
		Scope:   scope,
		Records: c.records(),
	}, nil
}

func (c NodeTerminalsConfig) build(account cliowner.Account, mark pairingMark) (*nodeterminals.Terminals, error) {
	if err := adoptPairing(c.State.Root, mark); err != nil {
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
		On:      func() (bool, error) { return NodeTerminalsOn(c.State.Root) },
		Open:    startingFolder(NewFolderSource(c.State.Root, c.State.Path), person),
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

func (o NodeOptions) startTerminals() *nodeterminals.Terminals {
	if o.Terminals == nil || !o.Account.Valid() {
		return nil
	}
	terminals, err := o.Terminals(o.Account, o.pairing)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "taskto node: terminals are not available:", err)
		return nil
	}
	return terminals
}

func (o *NodeOptions) useTerminals(terminals *nodeterminals.Terminals) {
	o.terminals = terminals.Handler()
	attach := o.attach
	o.attach = func(link *NodeLink) {
		if attach != nil {
			attach(link)
		}
		terminals.Watch(link)
	}
	if o.Idle != nil {
		o.Idle.Add(terminals.Quiesce)
	}
}
