//go:build linux

package hostmetrics

import (
	"errors"
	"syscall"
	"testing"
)

func TestTheBytesOfAStatfsAreCountedInFragmentsAndTheAvailableCounterIsNotTheFreeOne(t *testing.T) {
	var st syscall.Statfs_t
	st.Blocks, st.Bfree, st.Bavail = 1000, 300, 120
	st.Frsize, st.Bsize = 4096, 65536
	d, err := diskOfStatfs(st)
	if err != nil {
		t.Fatal(err)
	}
	want := Disk{TotalBytes: 1000 * 4096, UsedBytes: 700 * 4096, FreeBytes: 300 * 4096, AvailableBytes: 120 * 4096, HasAvailable: true}
	if d != want {
		t.Fatalf("%+v, want %+v", d, want)
	}
}

func TestAStatfsWithoutAFragmentSizeIsCountedInBlocks(t *testing.T) {
	var st syscall.Statfs_t
	st.Blocks, st.Bfree, st.Bavail = 1000, 300, 120
	st.Bsize = 4096
	d, err := diskOfStatfs(st)
	if err != nil || d.TotalBytes != 1000*4096 || d.AvailableBytes != 120*4096 || d.FreeBytes != 300*4096 {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestAStatfsWithNoUnitIsUnsupported(t *testing.T) {
	var st syscall.Statfs_t
	st.Blocks, st.Bfree, st.Bavail = 1000, 300, 120
	if _, err := diskOfStatfs(st); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("%v", err)
	}
}
