package hostmetrics

import "math"

func diskOf(blocks, free, avail, block uint64) (Disk, error) {
	if block == 0 || blocks > math.MaxInt64/block {
		return Disk{}, ErrUnsupported
	}
	total := blocks * block
	if total == 0 || free > blocks {
		return Disk{}, ErrUnsupported
	}
	d := Disk{UsedBytes: (blocks - free) * block, FreeBytes: free * block, TotalBytes: total}
	if avail <= free {
		d.AvailableBytes, d.HasAvailable = avail*block, true
	}
	return d, nil
}
