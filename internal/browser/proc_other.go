//go:build !unix

package browser

import (
	"errors"
	"os"
	"os/exec"
)

type signal int

const (
	sigTerm signal = 15
	sigKill signal = 9
)

func NewGroup(*exec.Cmd) {}

func NewSession(*exec.Cmd) {}

var processGone = func(int) bool { return false }

func lockExclusive(*os.File) error { return errors.New("browsers need a Unix system") }

func signalGroup(int, signal) error { return errors.New("browsers need a Unix system") }
