package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func sameFile(one, other string) (bool, error) {
	a, err := os.Open(one)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := os.Open(other)
	if err != nil {
		return false, err
	}
	defer b.Close()
	left, right := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		n, errA := io.ReadFull(a, left)
		m, errB := io.ReadFull(b, right)
		if !bytes.Equal(left[:n], right[:m]) {
			return false, nil
		}
		if errA != nil || errB != nil {
			ends := func(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }
			if ends(errA) && ends(errB) {
				return true, nil
			}
			return false, errors.Join(errA, errB)
		}
	}
}

func programFailure(ctx context.Context, err error) updateReason {
	if err == nil {
		return ""
	}
	_, ended := errors.AsType[*exec.ExitError](err)
	if ctx.Err() == nil && (ended || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOEXEC)) {
		return reasonPackage
	}
	return reasonTool
}

func saysVersion(ctx context.Context, program, want string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "--version")
	hideConsole(cmd)
	cmd.Env, cmd.WaitDelay = cleanEnvironment(os.Environ()), outputWait
	out, err := cmd.Output()
	if failure := programFailure(ctx, err); failure == reasonTool {
		return fmt.Errorf("%s: %w", filepath.Base(program), errors.Join(err, failure))
	}
	if err != nil || strings.TrimSpace(string(out)) != want {
		return fmt.Errorf("%s says it is %q (%w), and %s was expected", filepath.Base(program), out, errors.Join(err, reasonPackage), want)
	}
	return nil
}
