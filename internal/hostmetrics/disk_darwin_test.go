//go:build darwin

package hostmetrics

import (
	"errors"
	"syscall"
	"testing"
)

func TestTheBytesOfAStatfsAreCountedInBlocksAndTheAvailableCounterIsNotTheFreeOne(t *testing.T) {
	var st syscall.Statfs_t
	st.Blocks, st.Bfree, st.Bavail = 1000, 300, 120
	st.Bsize = 4096
	d, err := diskOfStatfs(st)
	if err != nil {
		t.Fatal(err)
	}
	want := Disk{TotalBytes: 1000 * 4096, UsedBytes: 700 * 4096, FreeBytes: 300 * 4096, AvailableBytes: 120 * 4096, HasAvailable: true}
	if d != want {
		t.Fatalf("%+v, want %+v", d, want)
	}
}

func TestAStatfsWithNoBlockSizeIsUnsupported(t *testing.T) {
	var st syscall.Statfs_t
	st.Blocks, st.Bfree, st.Bavail = 1000, 300, 120
	if _, err := diskOfStatfs(st); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("%v", err)
	}
}
