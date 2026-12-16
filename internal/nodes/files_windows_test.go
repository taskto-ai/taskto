package nodes

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func testWindowsArchive(t *testing.T, name string) io.Reader {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: "f/" + name, Typeflag: tar.TypeReg, Size: 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("text")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &b
}

func TestWindowsGateFiles(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := testWindowsSession(t)
	s.operations = &cliworker.WindowsNode{}
	h := sessionHarness(t, s)
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	a := testAccount
	lim := cliworker.DefaultFileLimits()
	const file = "space/private.txt"
	other := a
	other.User++
	if _, err := client.FilesPut(ctx, other, 1, lim, nil, testWindowsArchive(t, file)); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatal("another user", err)
	}
	if logContains(s, "files-put") {
		t.Fatal("wrong account reached storage")
	}
	if _, err := client.FilesPut(ctx, a, 1, lim, nil, testWindowsArchive(t, "space/aux.txt")); !errors.Is(err, cliworker.ErrFilesInvalid) {
		t.Fatal("device", err)
	}
	res, err := client.FilesPut(ctx, a, 1, lim, nil, testWindowsArchive(t, file))
	if err != nil || len(res.Written) != 1 {
		t.Fatal(res, err)
	}
	if err := client.FilesCollect(ctx, a, 2, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatal("foreign folder", err)
	}
	if _, err := client.FilesRemove(ctx, other, 1); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatal("foreign removal", err)
	}
	if _, err := client.FilesPut(ctx, a, 1, lim, nil, testWindowsArchive(t, "space/Private.txt")); !errors.Is(err, cliworker.ErrFilesInvalid) {
		t.Fatal("case alias", err)
	}
	base := filepath.Join(filepath.Dir(s.dir), "work")
	dirs, err := os.ReadDir(base)
	if err != nil || len(dirs) != 1 {
		t.Fatal(dirs, err)
	}
	dir := filepath.Join(base, dirs[0].Name(), "c1", "files", "space")
	path := filepath.Join(dir, "private.txt")
	if err := os.WriteFile(path, []byte("edit"), 0600); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := client.FilesCollect(ctx, a, 1, lim, res.Written, &data); err != nil {
		t.Fatal(err)
	}
	var got []string
	report, err := cliworker.ReadCollected(&data, lim, func(f cliworker.CollectedFile, r io.Reader) error {
		b, err := io.ReadAll(r)
		got = append(got, f.Path+"="+string(b))
		return err
	})
	if err != nil || !slices.Equal(got, []string{file + "=edit"}) || len(report.Gone) != 0 {
		t.Fatal(got, report, err)
	}
	alias := filepath.Join(base, "outside")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if err := client.FilesCollect(ctx, a, 1, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrFilesInvalid) {
		t.Fatal("linked collection", err)
	}
	if _, err := client.FilesRemove(ctx, a, 1); err == nil {
		t.Fatal("linked deletion")
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FilesPut(ctx, a, 1, lim, []string{file}, testWindowsArchive(t, "space/new.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old file survived", err)
	}
	for _, want := range []bool{true, false} {
		if removed, err := client.FilesRemove(ctx, a, 1); err != nil || removed != want {
			t.Fatal(removed, err)
		}
	}
	log := windowsLog(t, s, "session.log")
	if strings.Contains(log, "private.txt") || !strings.Contains(log, " files-remove\n") || !strings.Contains(log, " files-collect\n") || !strings.Contains(log, " files-failed\n") {
		t.Fatal(log)
	}
}

func TestWindowsGateInterruptedUpload(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := testWindowsSession(t)
	s.operations = &cliworker.WindowsNode{}
	h := sessionHarness(t, s)
	client, conn := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	lim := cliworker.DefaultFileLimits()
	const file = "space/private.txt"
	a := testAccount
	seed, err := client.FilesPut(ctx, a, 1, lim, nil, testWindowsArchive(t, file))
	if err != nil || len(seed.Written) != 1 {
		t.Fatal(seed, err)
	}
	base := filepath.Join(filepath.Dir(s.dir), "work")
	dirs, err := os.ReadDir(base)
	if err != nil || len(dirs) != 1 {
		t.Fatal(err)
	}
	dir := filepath.Join(base, dirs[0].Name(), "c1", "files", "space")
	in, send := io.Pipe()
	defer in.Close()
	defer send.Close()
	done := make(chan error, 1)
	go func() {
		_, err := client.FilesPut(ctx, a, 1, lim, nil, in)
		done <- err
	}()
	tw := tar.NewWriter(send)
	if err := tw.WriteHeader(&tar.Header{Name: "f/" + file, Typeflag: tar.TypeReg, Size: 12}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	awaitGate(t, "partial file", func() bool {
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 2
	})
	if _, err := client.FilesRemove(ctx, a, 1); !errors.Is(err, cliworker.ErrBusy) {
		t.Fatal("concurrent delete", err)
	}
	_ = conn.Close()
	_ = send.CloseWithError(io.ErrUnexpectedEOF)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("upload succeeded")
		}
	case <-ctx.Done():
		t.Fatal("upload blocked")
	}
	awaitGate(t, "upload cleaned up", func() bool {
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 1 && logContains(s, "files-failed")
	})
	again, _ := sessionClient(t, h, 2)
	var data bytes.Buffer
	if err := again.FilesCollect(ctx, a, 1, lim, seed.Written, &data); err != nil {
		t.Fatal(err)
	}
	report, err := cliworker.ReadCollected(&data, lim, func(cliworker.CollectedFile, io.Reader) error {
		t.Fatal("published a partial file")
		return nil
	})
	if err != nil || len(report.Gone) != 0 {
		t.Fatal(report, err)
	}
}
