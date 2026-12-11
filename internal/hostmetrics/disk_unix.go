//go:build linux || darwin

package hostmetrics

import "syscall"

func statDisk(dir string) (Disk, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return Disk{}, err
	}
	return diskOfStatfs(st)
}
