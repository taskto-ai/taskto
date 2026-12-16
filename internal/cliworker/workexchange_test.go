package cliworker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/winsec"
)

type testWork struct{ *os.Root }

func (f testWork) write(name string, source io.Reader) error {
	if err := f.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	b, err := io.ReadAll(source)
	if err != nil {
		return err
	}
	return f.WriteFile(name, b, 0600)
}
func (f testWork) open(name string, dir bool) (*os.File, error) {
	if name == "" {
		name = "."
	}
	stat, err := f.Lstat(name)
	if err != nil {
		return nil, err
	}
	if stat.IsDir() != dir || stat.Mode()&fs.ModeSymlink != 0 {
		return nil, winsec.ErrObject
	}
	return f.Open(name)
}
func (f testWork) remove(name string, dir bool) error {
	if name == "" {
		return nil
	}
	if _, err := f.Lstat(name); err != nil {
		return err
	}
	return f.Remove(name)
}

func workTest(t *testing.T) *workExchange {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return &workExchange{ctx: t.Context(), folder: testWork{root}, lim: DefaultFileLimits()}
}

func sendWork(t *testing.T, names ...string) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, name := range names {
		if err := tw.WriteHeader(&tar.Header{Name: "f/" + name, Typeflag: tar.TypeReg, Size: 3}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("abc")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestWindowsStreamFileExchange(t *testing.T) {
	x := workTest(t)
	result, err := x.put(nil, sendWork(t, "a/still", "a/changed", "b/gone"))
	if err != nil || result.check(x.lim) != nil || len(result.Written) != 3 {
		t.Fatal(result, err)
	}
	if _, err := x.put([]string{"b"}, sendWork(t, "a/new")); err != nil {
		t.Fatal(err)
	}
	if err := x.folder.write("a/changed", strings.NewReader("xyz")); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := x.collect(result.Written, &b); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	report, err := ReadCollected(&b, x.lim, func(f CollectedFile, r io.Reader) error {
		data, err := io.ReadAll(r)
		got[f.Path] = string(data)
		return err
	})
	if err != nil || len(got) != 2 || got["a/new"] != "abc" || got["a/changed"] != "xyz" || !slices.Equal(report.Gone, []string{"b/gone"}) {
		t.Fatal(err, got, report)
	}
	if err := x.erase(""); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsStreamFileRefusals(t *testing.T) {
	for _, name := range []string{"../outer", "a/.git/secret", "NUL.txt", "COM1", "name:stream", "x.", "a/trailing ", "a\\bad", "X~1", "a//b", "/root", "C:drive", "a/../b"} {
		x := workTest(t)
		if _, err := x.put(nil, sendWork(t, name)); !errors.Is(err, ErrFilesInvalid) {
			t.Fatal(name, err)
		}
		if _, err := x.put([]string{name}, sendWork(t)); !errors.Is(err, ErrFilesInvalid) {
			t.Fatal(name, err)
		}
		if err := x.collect([]FileState{{Path: name}}, io.Discard); !errors.Is(err, ErrFilesInvalid) {
			t.Fatal(name, err)
		}
	}
	for _, pair := range [][]string{{"data/item", "Data/item"}, {"data/item", "data/ITEM"}, {"data/item", "data/item"}} {
		if _, err := workTest(t).put(nil, sendWork(t, pair...)); !errors.Is(err, ErrFilesInvalid) {
			t.Fatal(pair, err)
		}
	}
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: "f/link", Linkname: "not-local", Typeflag: tar.TypeSymlink}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := workTest(t).put(nil, &b); !errors.Is(err, ErrFilesInvalid) {
		t.Fatal(err)
	}
}

func TestWindowsStreamIncompleteCollectCannotDelete(t *testing.T) {
	x := workTest(t)
	if _, err := x.put(nil, sendWork(t, "a/item", "a/second")); err != nil {
		t.Fatal(err)
	}
	x.lim.Files = 1
	var b bytes.Buffer
	x.count = 0
	if err := x.collect([]FileState{{Path: "absent"}}, &b); !errors.Is(err, ErrFilesLimit) {
		t.Fatal(err)
	}
	if _, err := ReadCollected(&b, x.lim, func(CollectedFile, io.Reader) error { return nil }); !errors.Is(err, ErrIncompleteCollect) {
		t.Fatal(err)
	}
	for _, lim := range []FileLimits{{Files: 1, Bytes: 6, File: 6}, {Files: 2, Bytes: 5, File: 3}, {Files: 2, Bytes: 6, File: 2}} {
		y := workTest(t)
		y.lim = lim
		if _, err := y.put(nil, sendWork(t, "a", "b")); !errors.Is(err, ErrFilesLimit) {
			t.Fatal(lim, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	x.ctx = ctx
	if err := x.erase(""); !errors.Is(err, ErrFilesTimeout) {
		t.Fatal(err)
	}
}
