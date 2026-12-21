//go:build unix

package main

import "taskto.ai/taskto/internal/cliworker/clitest"

func serveAsFakeCLI() { clitest.Main() }
