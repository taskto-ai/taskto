//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func internalSum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func uploadAccount() cliowner.Account {
	return cliowner.Account{User: 1, Identity: IdentityForTest(1)}
}

func newUploadRig(t *testing.T, state, work string) (*Worker, nodeFiles) {
	t.Helper()
	w, err := New(Config{Node: &NodeMode{StateDir: state, WorkDir: work}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w, nodeFiles{w}
}

func TestUploadFinishNeverPublishesBytesItDidNotHash(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	w, nf := newUploadRig(t, state, work)
	ctx := context.Background()
	data := bytes.Repeat([]byte("a"), 500)
	st, err := nf.UploadStart(ctx, uploadAccount(), 7, UploadSpec{Path: "x/a.bin", Size: 500, SHA256: internalSum(data)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nf.UploadAppend(ctx, uploadAccount(), 7, st.ID, ContentRange{Start: 0, End: 499, Total: 500}, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(realDir(t, work), w.node.pairing, ".partial", "c7", st.ID+".part")
	openRaceForTest = func(stage string) {
		if stage != "upload-hashed" {
			return
		}
		other := bytes.Repeat([]byte("b"), 500)
		if err := os.Remove(part); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(part, other, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { openRaceForTest = nil })
	if _, err := nf.UploadFinish(ctx, uploadAccount(), 7, st.ID); !errors.Is(err, ErrUploadHash) {
		t.Fatalf("finish: %v", err)
	}
	files := filepath.Join(realDir(t, work), w.node.pairing, "c7", "files", "x", "a.bin")
	if _, err := os.Lstat(files); err == nil {
		t.Fatal("bytes that were never hashed were published")
	}
}

func openCount(b *uploadBook) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.open)
}

func realDir(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestUploadStartupSweepNeverFollowsAPairingLinkIntoAnotherPairing(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	victim := "aaaaaaaaaaaaaaaa"
	mine := "bbbbbbbbbbbbbbbb"
	stage := filepath.Join(work, victim, ".partial", "c7")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("c", 32)
	data := []byte("kept")
	meta := `{"path":"a.bin","size":4,"sha256":"` + internalSum(data) + `"}`
	if err := os.WriteFile(filepath.Join(stage, id+".json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, id+".part"), data[:2], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(work, mine)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "pairing-id"), []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	w, _ := newUploadRig(t, state, work)
	if n := openCount(w.node.uploads); n != 0 {
		t.Fatalf("%d uploads were adopted through a link", n)
	}
	for _, name := range []string{id + ".json", id + ".part"} {
		if _, err := os.Stat(filepath.Join(stage, name)); err != nil {
			t.Errorf("another pairing's %s was touched: %v", name, err)
		}
	}
}

func TestUploadReservationStaysUntilTheBytesAreGone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores a folder's mode")
	}
	state, work := t.TempDir(), t.TempDir()
	now := time.Now()
	var shift atomic.Int64
	w, err := New(Config{Node: &NodeMode{StateDir: state, WorkDir: work, MaxStaging: 2 << 20, Now: func() time.Time { return now.Add(time.Duration(shift.Load())) }}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	nf := nodeFiles{w}
	ctx := context.Background()
	spec := func(p string) UploadSpec { return UploadSpec{Path: p, Size: 2 << 20, SHA256: internalSum([]byte(p))} }
	if _, err := nf.UploadStart(ctx, uploadAccount(), 7, spec("a.bin")); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(realDir(t, work), w.node.pairing, ".partial", "c7")
	if err := os.Chmod(stage, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stage, 0o700) })
	shift.Store(int64(25 * time.Hour))
	if _, err := nf.UploadStart(ctx, uploadAccount(), 7, spec("b.bin")); !errors.Is(err, ErrUploadFull) {
		t.Fatalf("the space of bytes that could not be unlinked was handed out: %v", err)
	}
	if err := os.Chmod(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := nf.UploadStart(ctx, uploadAccount(), 7, spec("b.bin")); err != nil {
		t.Fatalf("after the bytes were gone: %v", err)
	}
}

func TestUploadSweeperRemovesIdleUploadsWithNoNewStart(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	now := time.Now()
	var shift atomic.Int64
	w, err := New(Config{Node: &NodeMode{StateDir: state, WorkDir: work, UploadSweep: 10 * time.Millisecond, Now: func() time.Time { return now.Add(time.Duration(shift.Load())) }}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	nf := nodeFiles{w}
	st, err := nf.UploadStart(context.Background(), uploadAccount(), 7, UploadSpec{Path: "a.bin", Size: 10, SHA256: internalSum([]byte("x"))})
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(realDir(t, work), w.node.pairing, ".partial", "c7")
	if _, err := os.Stat(filepath.Join(stage, st.ID+".part")); err != nil {
		t.Fatal(err)
	}
	shift.Store(int64(25 * time.Hour))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(stage, st.ID+".part")); err != nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("an idle upload outlived its day with the node running")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
