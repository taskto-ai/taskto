//go:build unix && !linux

package cliworker

func noNewPrivs() error { return nil }
