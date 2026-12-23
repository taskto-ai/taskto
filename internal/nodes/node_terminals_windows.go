package nodes

import (
	"errors"
	"os"

	"taskto.ai/taskto/internal/nodefolders"
	"taskto.ai/taskto/internal/shellterm"
)

var (
	errNodeShellName    = errors.New("the shell is powershell, pwsh or cmd")
	errNodeShellMissing = errors.New("that shell is not installed for everyone on this computer: powershell and cmd come with Windows, and pwsh is PowerShell 7 in the Program Files folder")
)

func (s *NodeState) dir() nodeStateDir { return s }

func (s *NodeState) folders() nodefolders.Source { return NewFolderSource(s) }

func peekNodeSettings(state *NodeState) (NodeSettings, error) { return readNodeConfig(state) }

func UseNodeShell(state *NodeState, name string) error {
	if !nodeShellAvailable(name) {
		return errNodeShellName
	}
	if _, err := shellterm.ShellProgram(name); err != nil {
		return errNodeShellMissing
	}
	return changeNodeSettings(state, func(settings *NodeSettings) error {
		settings.Terminals, settings.Shell = true, name
		return nil
	})
}

func NodeShell(state *NodeState) (string, error) {
	settings, err := peekNodeSettings(state)
	if err != nil || settings.Shell != "" {
		return settings.Shell, err
	}
	return shellterm.DefaultShell, nil
}

func (c NodeTerminalsConfig) engineConfig(person shellterm.Account) (shellterm.Config, error) {
	exe := c.exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return shellterm.Config{}, err
		}
	}
	return shellterm.Config{
		Exe:     exe,
		Account: person,
		Records: c.records(),
		Shell: func() (string, error) {
			name, err := NodeShell(c.State)
			if err != nil {
				return "", err
			}
			return shellterm.ShellProgram(name)
		},
	}, nil
}
