package pinned

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxStdout = 1 << 20
	maxStderr = 64 << 10
)

type Command struct {
	Argv   []string
	Dir    string
	Redact string
}

func (c Command) env() []string {
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + c.Dir,
		"TMPDIR=" + c.Dir,
		"LANG=C.UTF-8",
		"DO_NOT_TRACK=1",
	}
}

type capped struct {
	buf bytes.Buffer
	n   int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.n - c.buf.Len(); room < len(p) {
		c.cut = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

func Supported() bool { return groupsSupported }

func Run(ctx context.Context, c Command) ([]byte, error) {
	if !groupsSupported {
		return nil, errors.New("local engines need a Unix system")
	}
	cmd := exec.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Dir, cmd.Env = c.Dir, c.env()
	stdout, stderr := &capped{n: maxStdout}, &capped{n: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	newGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(c.Argv[0]), ctx.Err())
		}
		tail := lastLines(stderr.buf.String(), 3)
		if c.Redact != "" {
			tail = strings.ReplaceAll(tail, c.Redact, "[text]")
		}
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(c.Argv[0]), err, tail)
	}
	if stdout.cut {
		return nil, fmt.Errorf("%s: its output is over %d bytes", filepath.Base(c.Argv[0]), maxStdout)
	}
	return stdout.buf.Bytes(), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
