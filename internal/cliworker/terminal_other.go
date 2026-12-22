//go:build !linux

package cliworker

import (
	"context"
	"os"
)

func (*Worker) startTerminal(context.Context, account, TerminalSize) (terminalProcess, error) {
	return terminalProcess{}, ErrTerminalDisabled
}

func resizeTerminal(*os.File, TerminalSize) error {
	return ErrTerminalDisabled
}

func sizeOfTerminal(*os.File) (TerminalSize, error) {
	return TerminalSize{}, ErrTerminalDisabled
}
