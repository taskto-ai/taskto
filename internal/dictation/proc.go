package dictation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"taskto.ai/taskto/internal/pinned"
)

const (
	maxStdout = 8 << 20
	maxStderr = 64 << 10
)

type command struct {
	argv  []string
	dir   string
	stdin io.Reader
}

func (c command) env() []string {
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + c.dir,
		"TMPDIR=" + c.dir,
		"LANG=C.UTF-8",
		"CACTUS_TELEMETRY=0",
		"DO_NOT_TRACK=1",
	}
}

func run(ctx context.Context, c command) ([]byte, error) {
	if !pinned.Supported() {
		return nil, errors.New("local engines need a Unix system")
	}
	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin = c.dir, c.env(), c.stdin
	stdout, stderr := pinned.NewCapped(maxStdout), pinned.NewCapped(maxStderr)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	pinned.NewGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(c.argv[0]), ctx.Err())
		}
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(c.argv[0]), err, lastLines(string(stderr.Bytes()), 3))
	}
	if stdout.Cut() {
		return nil, fmt.Errorf("%s: its output is over %d bytes", filepath.Base(c.argv[0]), maxStdout)
	}
	return stdout.Bytes(), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
