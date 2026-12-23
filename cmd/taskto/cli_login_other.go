//go:build !linux && !darwin

package main

import (
	"context"
	"errors"
	"io"
)

func runCLILogin(context.Context, []string, func(string) string, io.Writer, io.Writer) error {
	return errors.New("signing in to a coding agent from the command line runs on Linux and macOS only")
}
