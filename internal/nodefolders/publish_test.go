package nodefolders_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodefolders"
)

const commitAttempt = "00000000000000000000000000000001"

func staged(t *testing.T, r *rig, path string, data []byte) (*os.Root, *nodefolders.Uploads, string) {
	t.Helper()
	root, err := os.OpenRoot(r.shared)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	sum := sha256.Sum256(data)
	spec := nodefolders.UploadSpec{Path: path, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	uploads := nodefolders.NewUploads()
	started, err := uploads.Start(root, true, readWriteID, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uploads.Append(root, true, started.ID, cliworker.ContentRange{Start: 0, End: int64(len(data)) - 1, Total: int64(len(data))}, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if _, err := uploads.Finish(root, true, started.ID); err != nil {
		t.Fatal(err)
	}
	return root, uploads, started.ID
}

func TestAStagingNameThatCannotBeRemovedFailsTheCommitAndCanBeRetried(t *testing.T) {
	r := newRig(t)
	data := []byte("published once")
	root, uploads, id := staged(t, r, "out.txt", data)
	restore := nodefolders.SetRemoveStaged(func(*os.Root, string) error { return errors.New("held open elsewhere") })
	if _, err := uploads.Commit(context.Background(), root, true, id, commitAttempt); err == nil {
		t.Fatal("the commit reported success with a staging name left over")
	}
	restore()
	if _, err := os.Stat(filepath.Join(r.shared, "out.txt")); err == nil {
		t.Fatal("the published file was left aliased to the staging name")
	}
	if _, err := uploads.Commit(context.Background(), root, true, id, commitAttempt); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(r.shared, "out.txt")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("published %q, %v", got, err)
	}
}

func TestWhereLinksFailTheExactVerifiedBytesAreFilledInAtomically(t *testing.T) {
	r := newRig(t)
	data := bytes.Repeat([]byte("verified bytes "), 1000)
	root, uploads, id := staged(t, r, "sub/out.bin", data)
	defer nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("no hard links here") })()
	if _, err := uploads.Commit(context.Background(), root, true, id, commitAttempt); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(r.shared, "sub", "out.bin")); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("published %d bytes, %v", len(got), err)
	}
	entries, _ := os.ReadDir(filepath.Join(r.shared, "sub"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".taskto-") {
			t.Fatalf("a temporary file was left: %s", e.Name())
		}
	}
}

func TestACopyWhoseSourceChangedAfterVerificationIsRefused(t *testing.T) {
	r := newRig(t)
	root, uploads, id := staged(t, r, "out.txt", []byte("the real bytes"))
	defer nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("no hard links here") })()
	defer nodefolders.SetRenameNew(func(dir *os.File, from, to string) error {
		if err := os.WriteFile(filepath.Join(dir.Name(), from), []byte("tampered bytes"), 0o644); err != nil {
			return err
		}
		return nodefolders.ErrNoAtomicRename
	})()
	if _, err := uploads.Commit(context.Background(), root, true, id, commitAttempt); !errors.Is(err, nodefolders.ErrChanged) {
		t.Fatalf("a tampered copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "out.txt")); err == nil {
		t.Fatal("tampered bytes were published")
	}
}
