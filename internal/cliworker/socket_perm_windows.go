package cliworker

import "os"

func staleSocket(mode os.FileMode) bool {
	return mode.Type() == os.ModeSocket || mode.Type() == os.ModeIrregular
}

func restrictSocket(string, os.FileMode) error { return nil }
