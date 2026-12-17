package nodes

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func processInfo(pid int) (*unix.KinfoProc, error) {
	list, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if err != nil {
		return nil, err
	}
	if len(list) != 1 || int(list[0].Proc.P_pid) != pid {
		return nil, fmt.Errorf("%w: %d", errNoProcess, pid)
	}
	return &list[0], nil
}
