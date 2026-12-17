//go:build unix

package nodejobs

import (
	"errors"
	"os"
)

var errRoot = errors.New("refusing to run a job as root (docs/agent-safety.md)")

func harden() error {
	if err := refuseRoot(os.Getuid(), os.Geteuid()); err != nil {
		return err
	}
	return noNewPrivs()
}

func refuseRoot(uid, euid int) error {
	if uid == 0 || euid == 0 {
		return errRoot
	}
	return nil
}
