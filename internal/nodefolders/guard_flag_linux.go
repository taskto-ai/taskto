//go:build linux

package nodefolders

import "golang.org/x/sys/unix"

const searchOnly = unix.O_PATH
