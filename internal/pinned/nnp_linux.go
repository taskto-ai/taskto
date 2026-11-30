package pinned

import (
	"os/exec"
	"runtime"

	"golang.org/x/sys/unix"
)

func init() { start = startWithoutNewPrivs }

func startWithoutNewPrivs(cmd *exec.Cmd) error {
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			started <- err
			return
		}
		started <- cmd.Start()
	}()
	return <-started
}
