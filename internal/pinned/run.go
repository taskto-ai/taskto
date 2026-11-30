package pinned

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const maxStdout = 1 << 20

var euid = os.Geteuid

var start = func(cmd *exec.Cmd) error { return cmd.Start() }

type Command struct {
	Argv []string
	Dir  string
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
	if euid() == 0 {
		return nil, errors.New("a local engine does not run as root")
	}
	cmd := exec.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Dir, cmd.Env = c.Dir, c.env()
	stdout := &capped{n: maxStdout}
	cmd.Stdout = stdout
	newGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	err := start(cmd)
	if err == nil {
		err = cmd.Wait()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(c.Argv[0]), ctx.Err())
		}
		return nil, fmt.Errorf("%s failed: %w", filepath.Base(c.Argv[0]), err)
	}
	if stdout.cut {
		return nil, fmt.Errorf("%s: its output is over %d bytes", filepath.Base(c.Argv[0]), maxStdout)
	}
	return stdout.buf.Bytes(), nil
}
