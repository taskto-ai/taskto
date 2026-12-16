//go:build linux || darwin

package cliworker

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

var errUntrustedProgram = errors.New("the CLI program is not one this computer trusts")

var trustedUID = os.Geteuid

func trustedInfo(st *unix.Stat_t, wantDir bool) bool {
	kind := st.Mode & unix.S_IFMT
	if wantDir {
		if kind != unix.S_IFDIR {
			return false
		}
	} else if kind != unix.S_IFREG || st.Mode&0o111 == 0 {
		return false
	}
	owner := int(st.Uid)
	return (owner == 0 || owner == trustedUID()) && st.Mode&0o022 == 0
}
