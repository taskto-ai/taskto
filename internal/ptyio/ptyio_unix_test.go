//go:build linux || darwin

package ptyio

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"
)

func TestHistoryKeepsTheEndOfMoreThanItHolds(t *testing.T) {
	h := make(History, 8)
	end := h.Append(0, []byte("abc"))
	end = h.Append(end, []byte("0123456789ABCDEF"))
	start, data := h.Read(0, 0, end)
	if end != 19 || start != 11 || !bytes.Equal(data, []byte("89ABCDEF")) {
		t.Fatalf("end %d, start %d, data %q", end, start, data)
	}
	if start, data = h.Read(0, 17, end); start != 17 || string(data) != "EF" {
		t.Fatalf("with a floor: start %d, data %q", start, data)
	}
}

func TestSizesAreBounded(t *testing.T) {
	for size, want := range map[Size]bool{{1, 1}: true, {1000, 1000}: true, {0, 1}: false, {1, 0}: false, {1001, 1}: false, {1, 1001}: false} {
		if size.Valid() != want {
			t.Errorf("%+v is valid: %v", size, size.Valid())
		}
	}
}

func pair(t *testing.T) (master, peer *os.File) {
	t.Helper()
	master, err := OpenMaster()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = master.Close() })
	if peer, err = OpenPeer(master); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return master, peer
}

func TestASizeIsHeldOnlyUntilItsTime(t *testing.T) {
	master, peer := pair(t)
	now := time.Now()
	want, own := Size{Cols: 120, Rows: 44}, Size{Cols: 80, Rows: 24}
	for name, c := range map[string]struct {
		until time.Time
		size  Size
	}{"held": {now.Add(time.Second), want}, "settled": {now, own}} {
		if err := Resize(peer, own); err != nil {
			t.Fatal(err)
		}
		Settle(master, want, c.until, now)
		if got, err := SizeOf(master); err != nil || got != c.size {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestAWaitingReadOfATerminalEndsAtItsDeadline(t *testing.T) {
	master, peer := pair(t)
	if info, err := peer.Stat(); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the terminal's device is %v, %v", info.Mode(), err)
	}
	if err := master.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := master.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read: %v", err)
	}
}
