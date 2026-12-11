//go:build linux || darwin

package hostmetrics

import (
	"path/filepath"
	"testing"
)

func TestTheDiskOfADirectoryIsItsFilesystem(t *testing.T) {
	d, err := statDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if d.TotalBytes == 0 || d.UsedBytes > d.TotalBytes {
		t.Fatalf("disk %+v", d)
	}
}

func TestTheDiskOfAMissingDirectoryIsAnError(t *testing.T) {
	if _, err := statDisk(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing directory had a disk")
	}
}

func TestTheDiskKeepsFreeAndAvailableApart(t *testing.T) {
	d, err := statDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if d.UsedBytes+d.FreeBytes != d.TotalBytes {
		t.Fatalf("used %d and free %d are not the total %d", d.UsedBytes, d.FreeBytes, d.TotalBytes)
	}
	if !d.HasAvailable || d.AvailableBytes > d.FreeBytes {
		t.Fatalf("available %d (known %v) is not within free %d", d.AvailableBytes, d.HasAvailable, d.FreeBytes)
	}
}
