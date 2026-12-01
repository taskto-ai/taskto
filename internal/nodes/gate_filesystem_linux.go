package nodes

import (
	"fmt"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

func ExecGateWithHiddenHome(home, program string, args, env []string) error {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" || !filepath.IsAbs(program) {
		return fmt.Errorf("invalid gate filesystem paths")
	}
	runtime.LockOSThread()
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("create gate mount namespace: %w", err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make gate mounts private: %w", err)
	}
	if err := unix.Mount("tmpfs", home, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=000,size=4096"); err != nil {
		return fmt.Errorf("hide gate home: %w", err)
	}
	if err := unix.Exec(program, args, env); err != nil {
		return fmt.Errorf("exec gate: %w", err)
	}
	return nil
}
