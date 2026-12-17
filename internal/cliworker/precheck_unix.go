//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type headBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	max     int
	dropped bool
}

func (h *headBuffer) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.max - h.buf.Len()
	if room < len(p) {
		h.dropped = true
	}
	if room > 0 {
		h.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (h *headBuffer) result() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.buf.String(), h.dropped
}

func precheckEnv(dirs Dirs, path string) []string {
	return []string{"PATH=" + path, "HOME=" + dirs.Home, "LANG=C.UTF-8", "TMPDIR=" + dirs.Tmp}
}

func runPrecheck(req helperRequest, layout Layout, stdout io.Writer) error {
	if err := CheckPrecheckCommand(req.Command); err != nil {
		return err
	}
	if err := unprivileged(req); err != nil {
		return err
	}
	setUmask(0o077)
	dirs, err := layout.Ensure(req.Home)
	if err != nil {
		return err
	}
	if err := watchParent(); err != nil {
		return err
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devnull.Close()
	captured := &headBuffer{max: PrecheckMaxOutput}
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", req.Command)
	cmd.Dir = dirs.Home
	cmd.Env = precheckEnv(dirs, req.Path)
	cmd.Stdin = devnull
	cmd.Stdout, cmd.Stderr = captured, captured
	cmd.WaitDelay = precheckWaitDelay
	if err := cmd.Start(); err != nil {
		return err
	}
	var once sync.Once
	var failure error
	emit := func(exit int, timedOut bool) {
		once.Do(func() {
			output, dropped := captured.result()
			res := PrecheckResult{Exit: exit, Output: output, Truncated: dropped, TimedOut: timedOut}
			failure = json.NewEncoder(stdout).Encode(res.bounded())
		})
	}
	timer := time.AfterFunc(PrecheckTimeout, func() {
		emit(-1, true)
		_ = signalGroup(os.Getpid(), sigKill)
	})
	_ = cmd.Wait()
	timer.Stop()
	emit(cmd.ProcessState.ExitCode(), false)
	return failure
}
