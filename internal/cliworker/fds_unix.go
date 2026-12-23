//go:build unix

package cliworker

import "taskto.ai/taskto/internal/ptyio"

var errDescriptorSweep = ptyio.ErrDescriptorSweep

func closeInheritedOnExec() error { return ptyio.CloseInheritedOnExec() }

func closeListedOnExec(dirs []string) error { return ptyio.CloseListedOnExec(dirs) }
