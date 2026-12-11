//go:build darwin

package hostmetrics

import "syscall"

func diskOfStatfs(st syscall.Statfs_t) (Disk, error) {
	if st.Bsize == 0 {
		return Disk{}, ErrUnsupported
	}
	return diskOf(st.Blocks, st.Bfree, st.Bavail, uint64(st.Bsize))
}
