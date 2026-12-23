//go:build linux || darwin

package nodes

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/nodeterminals"
	"taskto.ai/taskto/internal/shellterm"
)

const defaultLang = "C.UTF-8"

var langPattern = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

func shellLang(given string) string {
	if langPattern.MatchString(given) {
		return given
	}
	return defaultLang
}

func (s *NodeState) dir() nodeStateDir { return s.Root }

func (s *NodeState) folders() nodefolders.Source { return NewFolderSource(s.Root, s.Path) }

func peekNodeSettings(state *os.Root) (NodeSettings, error) {
	settings, _, err := readNodeConfig(state)
	return settings, err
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

func (o NodeOptions) startTerminals() *nodeterminals.Terminals {
	return o.Terminals.start(o.Account, o.pairing)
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
