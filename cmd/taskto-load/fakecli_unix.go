//go:build unix

package main

import (
	"os"
	"path/filepath"

	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/loadtest"
)

func serveAsFakeCLI() {
	if filepath.Base(os.Args[0]) == loadtest.FakeCLIName {
		clitest.Main()
	}
}
