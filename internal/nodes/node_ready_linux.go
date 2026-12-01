package nodes

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var ErrNodeNotProtected = errors.New("node process is not protected")

func ProtectNodeForHandoff() error {
	if err := CheckHandoffPolicy(); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("%w: set dumpability: %w", ErrNodeNotProtected, err)
	}
	return checkNodeProtection(unix.PrctlRetInt, os.ReadFile)
}

func checkNodeProtection(prctl func(int, uintptr, uintptr, uintptr, uintptr) (int, error), readFile func(string) ([]byte, error)) error {
	dumpable, err := prctl(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil || dumpable != 0 {
		return fmt.Errorf("%w: dumpability check", ErrNodeNotProtected)
	}
	status, err := readFile("/proc/self/status")
	if err != nil {
		return fmt.Errorf("%w: process status: %w", ErrNodeNotProtected, err)
	}
	found := false
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "TracerPid:") {
			if found || strings.TrimSpace(strings.TrimPrefix(line, "TracerPid:")) != "0" {
				return ErrNodeNotProtected
			}
			found = true
		}
	}
	if !found {
		return ErrNodeNotProtected
	}
	return nil
}
