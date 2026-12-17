//go:build linux || darwin

package nodes

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

func openGateHome(home string, owner uint32) (int, error) {
	fd, err := unix.Open("/", pathOpenFlag|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("invalid gate bootstrap home: %w", err)
	}
	parts := strings.Split(strings.TrimPrefix(home, "/"), "/")
	for i, part := range parts {
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			_ = unix.Close(fd)
			return -1, errors.New("invalid gate bootstrap home ancestor")
		}
		next, openErr := unix.Openat(fd, part, pathOpenFlag|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if openErr != nil {
			return -1, fmt.Errorf("invalid gate bootstrap home: %w", openErr)
		}
		fd = next
		if i == len(parts)-1 {
			if err = unix.Fstat(fd, &st); err != nil || st.Uid != owner {
				_ = unix.Close(fd)
				return -1, errors.New("invalid gate bootstrap home owner or type")
			}
		}
	}
	return fd, nil
}

func checkGateHome(home string, fd int) error {
	var pinned, current unix.Stat_t
	if unix.Fstat(fd, &pinned) != nil || unix.Lstat(home, &current) != nil || pinned.Dev != current.Dev || pinned.Ino != current.Ino || current.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errors.New("invalid gate bootstrap home changed")
	}
	return nil
}
