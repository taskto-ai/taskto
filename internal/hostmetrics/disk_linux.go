//go:build linux

package hostmetrics

import "syscall"

func diskOfStatfs(st syscall.Statfs_t) (Disk, error) {
	var unit uint64
	switch {
	case st.Frsize > 0:
		unit = uint64(st.Frsize)
	case st.Bsize > 0:
		unit = uint64(st.Bsize)
	default:
		return Disk{}, ErrUnsupported
	}
	return diskOf(st.Blocks, st.Bfree, st.Bavail, unit)
}
