package cliworker

import (
	"errors"
	"os/exec"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func startRestrictedShell(cmd *exec.Cmd, home string, done <-chan struct{}) error {
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := restrictShell(home); err != nil {
			started <- err
			return
		}
		started <- cmd.Start()
		<-done
	}()
	return <-started
}

func restrictShell(home string) error {
	if err := noNewPrivs(); err != nil {
		return err
	}
	const read = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR | unix.LANDLOCK_ACCESS_FS_EXECUTE
	const all = unix.LANDLOCK_ACCESS_FS_TRUNCATE*2 - 1
	rights := uint64(all)
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&rights)), unsafe.Sizeof(rights), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(fd))
	allow := func(path string, access uint64) error {
		pathFD, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer unix.Close(pathFD)
		if pathFD < 0 || pathFD > 1<<31-1 {
			return ErrTerminalDisabled
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(pathFD)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return errno
		}
		return nil
	}
	if err := allow(home, all); err != nil {
		return err
	}
	for _, path := range []string{"/usr", "/lib", "/lib64", "/bin", "/etc/terminfo"} {
		if err := allow(path, read); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	for _, path := range []string{"/dev/null", "/dev/tty", "/dev/urandom", "/dev/random", "/dev/zero"} {
		if err := allow(path, unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_WRITE_FILE|unix.LANDLOCK_ACCESS_FS_TRUNCATE); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
