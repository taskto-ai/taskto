//go:build !linux && !darwin

package hostmetrics

func statDisk(string) (Disk, error) { return Disk{}, ErrUnsupported }
