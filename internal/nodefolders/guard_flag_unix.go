//go:build unix && !linux && !darwin

package nodefolders

import "golang.org/x/sys/unix"

const searchOnly = unix.O_RDONLY
