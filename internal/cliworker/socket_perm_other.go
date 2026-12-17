//go:build !windows

package cliworker

import "os"

func staleSocket(mode os.FileMode) bool { return mode.Type() == os.ModeSocket }

func restrictSocket(path string, mode os.FileMode) error { return os.Chmod(path, mode) }
