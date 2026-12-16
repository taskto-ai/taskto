package cliworker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

var errUntrustedProgram = errors.New("the CLI program is not one this computer trusts")

type heldProgram struct {
	path string
	file *os.File
}

func openHeldProgram(path string) (*heldProgram, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errUntrustedProgram
	}
	if err := winproc.CheckProgramName(path); err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	owner, err := winsec.UserSID(token)
	if err != nil {
		return nil, err
	}
	dir, name := filepath.Dir(path), filepath.Base(path)
	if err := winsec.CheckOwnedDir(dir, owner); err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	file, err := winsec.OpenOwned(dir, name, owner)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUntrustedProgram, err)
	}
	return &heldProgram{path: path, file: file}, nil
}

func (p *heldProgram) close() { p.file.Close() }

func (p *heldProgram) exec(argv, env []string) error {
	return runProgram(p.path, argv, env)
}
