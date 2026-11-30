//go:build linux || darwin

package hostmetrics

import "syscall"

func statDisk(dir string) (Disk, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return Disk{}, err
	}
	block := uint64(st.Bsize)
	total := st.Blocks * block
	if total == 0 || st.Bfree > st.Blocks {
		return Disk{}, ErrUnsupported
	}
	return Disk{UsedBytes: (st.Blocks - st.Bfree) * block, TotalBytes: total}, nil
}
