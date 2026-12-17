//go:build !unix

package cliworker

func closeInheritedOnExec() error { return nil }
