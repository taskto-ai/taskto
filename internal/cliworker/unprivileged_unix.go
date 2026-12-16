//go:build unix

package cliworker

import (
	"errors"
	"fmt"
	"os"
)

func unprivileged(req helperRequest) error {
	if (os.Getuid() == 0 || os.Geteuid() == 0) && !req.AllowRoot {
		return errors.New("refusing to run an agent's program as root (docs/agent-safety.md)")
	}
	if err := noNewPrivs(); err != nil {
		return fmt.Errorf("setting no_new_privs: %w", err)
	}
	return nil
}
