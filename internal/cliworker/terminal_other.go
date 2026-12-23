//go:build !linux

package cliworker

import "context"

func (*Worker) startTerminal(context.Context, account, TerminalSize) (terminalProcess, error) {
	return terminalProcess{}, ErrTerminalDisabled
}
