//go:build linux

package hostmetrics

import "syscall"

func diskOfStatfs(st syscall.Statfs_t) (Disk, error) {
	unit := int64(st.Frsize)
	if unit <= 0 {
		unit = int64(st.Bsize)
	}
	if unit <= 0 {
		return Disk{}, ErrUnsupported
	}
	return diskOf(st.Blocks, st.Bfree, st.Bavail, uint64(unit))
}
