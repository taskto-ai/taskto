//go:build !darwin

package cliworker

func watchParent() error { return nil }

func RunWatch() int { return 2 }
