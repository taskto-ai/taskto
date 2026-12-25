package winsec

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func checkFile(t *testing.T, p Private, dir, name, expected string) {
	t.Helper()
	f, err := p.Open(dir, name)
	must(t, err)
	defer f.Close()
	got, err := io.ReadAll(f)
	must(t, err)
	if string(got) != expected {
		t.Fatalf("got %q, want %q", got, expected)
	}
}

func TestAtomicWrite(t *testing.T) {
	p, dir := state(t)
	must(t, p.WriteNew(dir, "record", []byte("original")))
	want(t, p.WriteNew(dir, "record", []byte("duplicate")), ErrWrite)
	checkFile(t, p, dir, "record", "original")
	held, err := p.Open(dir, "record")
	must(t, err)
	want(t, p.Replace(dir, "record", []byte("blocked")), ErrWrite)
	must(t, held.Close())
	checkFile(t, p, dir, "record", "original")
	must(t, p.Replace(dir, "record", []byte("replacement")))
	checkFile(t, p, dir, "record", "replacement")
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 1 || files[0].Name() != "record" {
		t.Fatalf("temporary file left after write: %v", files)
	}
}

func TestBoundedRetry(t *testing.T) {
	for _, tc := range []struct {
		err            error
		release, calls int
		want           error
	}{
		{windows.ERROR_ACCESS_DENIED, 3, 3, nil},
		{windows.ERROR_SHARING_VIOLATION, 2, 2, nil},
		{windows.ERROR_SHARING_VIOLATION, 6, 5, ErrWrite},
		{windows.ERROR_ALREADY_EXISTS, 2, 1, ErrWrite},
	} {
		calls := 0
		err := retryMove(func() error {
			calls++
			if calls == tc.release {
				return nil
			}
			return tc.err
		})
		want(t, err, tc.want)
		if calls != tc.calls {
			t.Fatalf("%v: got %d attempts, want %d", tc.err, calls, tc.calls)
		}
	}
}

func TestFlushBeforeWriteThroughMove(t *testing.T) {
	p, dir := state(t)
	for _, replace := range []bool{false, true} {
		flushed, moved := false, false
		flush := func(h windows.Handle) error {
			must(t, p.check(h, true))
			got, err := finalPath(h)
			must(t, err)
			if !strings.HasPrefix(got, `\\?\`+dir+`\.taskto-`) {
				t.Fatalf("not a temporary file in the destination directory: %s", got)
			}
			flushed = true
			return windows.FlushFileBuffers(h)
		}
		move := func(from, to *uint16, flags uint32) error {
			expected := uint32(windows.MOVEFILE_WRITE_THROUGH)
			if replace {
				expected |= windows.MOVEFILE_REPLACE_EXISTING
			}
			if !flushed || flags != expected {
				t.Fatalf("flushed=%v flags=%x, want %x", flushed, flags, expected)
			}
			moved = true
			return windows.MoveFileEx(from, to, flags)
		}
		must(t, p.write(dir, "record", []byte("original"), replace, flush, move))
		if !moved {
			t.Fatal("no move")
		}
	}
	fail := func(windows.Handle) error { return windows.ERROR_DISK_FULL }
	unexpected := func(*uint16, *uint16, uint32) error {
		t.Fatal("moved a file after a failed flush")
		return nil
	}
	want(t, p.write(dir, "record", nil, true, fail, unexpected), ErrWrite)
	checkFile(t, p, dir, "record", "original")
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(entries) != 1 {
		t.Fatalf("failed flush left files: %v", entries)
	}
}

func TestCancelledWorkDoesNotReplaceAFile(t *testing.T) {
	p, dir := state(t)
	must(t, p.WriteNew(dir, "file", []byte("old")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.WriteStream(ctx, dir, "file", strings.NewReader("changed")); err == nil {
		t.Fatal("committed after cancellation")
	}
	checkFile(t, p, dir, "file", "old")
}

func TestAWriteLeavesTheFoldersAboveItOpenToOtherWriters(t *testing.T) {
	p, dir := state(t)
	child := dir + `\sessions`
	must(t, p.EnsureDir(child))
	flushed := false
	flush := func(h windows.Handle) error {
		must(t, p.Replace(dir, "record", []byte("saved")))
		must(t, os.WriteFile(dir+`\plain`, nil, 0o600))
		flushed = true
		return windows.FlushFileBuffers(h)
	}
	moved := false
	move := func(from, to *uint16, flags uint32) error {
		if err := os.Rename(child, child+"-moved"); err == nil {
			t.Fatal("renamed the folder of a file being written")
		}
		if err := os.Rename(dir, dir+"-moved"); err == nil {
			t.Fatal("renamed a folder above a file being written")
		}
		moved = true
		return windows.MoveFileEx(from, to, flags)
	}
	must(t, p.write(child, "log", []byte("line"), true, flush, move))
	if !flushed || !moved {
		t.Fatalf("flushed %v, moved %v", flushed, moved)
	}
	checkFile(t, p, dir, "record", "saved")
	checkFile(t, p, child, "log", "line")
}
