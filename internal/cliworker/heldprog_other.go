//go:build !linux && !windows

package cliworker

import "errors"

var errHeldProgramUnsupported = errors.New("starting a program from a held descriptor needs Linux")

type heldProgram struct{}

func openHeldProgram(string) (*heldProgram, error) { return nil, errHeldProgramUnsupported }

func (*heldProgram) close() {}

func (*heldProgram) exec([]string, []string) error { return errHeldProgramUnsupported }
