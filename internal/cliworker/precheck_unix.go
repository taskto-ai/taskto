//go:build unix

package cliworker

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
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
	cmd := exec.Command("/bin/sh", "-c", req.Command)
	cmd.Dir = dirs.Home
	cmd.Env = precheckEnv(dirs, req.Path)
	cmd.Stdin = devnull
	cmd.Stdout, cmd.Stderr = captured, captured
	cmd.WaitDelay = precheckWaitDelay
	newGroup(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	pgid := cmd.Process.Pid
	var timedOut atomic.Bool
	timer := time.AfterFunc(PrecheckTimeout, func() {
		timedOut.Store(true)
		_ = signalGroup(pgid, sigKill)
	})
	_ = cmd.Wait()
	timer.Stop()
	_ = signalGroup(pgid, sigKill)
	output, dropped := captured.result()
	res := PrecheckResult{Exit: cmd.ProcessState.ExitCode(), Output: output, Truncated: dropped, TimedOut: timedOut.Load()}
	return json.NewEncoder(stdout).Encode(res.bounded())
}
