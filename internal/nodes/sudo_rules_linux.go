package nodes

import "golang.org/x/sys/unix"

func startedWithoutPrivileges() bool {
	set, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	return err != nil || set != 0
}
