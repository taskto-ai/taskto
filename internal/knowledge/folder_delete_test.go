package knowledge

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestFolderDeleteChecksPreviewAndPreservesHistory(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	first := must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("alpha"), "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "folder/sub/b.md", []byte("beta"), "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "folder/sub/audio.mp3", []byte("audio"), "", alice, ""))
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	if preview.Count != 3 || preview.Unversioned != 1 {
		t.Fatalf("preview = %+v", preview)
	}
	reader := sp
	reader.Access = access.Read
	_, err := s.DeleteFolder(ctx, reader, "folder", preview.Version, alice)
	wantErr(t, err, ErrReadOnly)
	must[Result](t)(s.Put(ctx, sp, "folder/new.md", []byte("new"), "", alice, ""))
	var logged []string
	s.SetRemovalBatch(func(_ access.Space, paths []string) error { logged = append(logged, paths...); return nil })
	_, err = s.DeleteFolder(ctx, sp, "folder", preview.Version, alice)
	wantErr(t, err, ErrConflict)
	if len(logged) != 0 {
		t.Fatalf("stale attempt logged %v", logged)
	}
	preview = must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	before := must[History](t)(s.History(ctx, sp, "", "", 0))
	_, unv, _ := s.Usage(sp)
	if unv == 0 {
		t.Fatal("unversioned bytes were not counted")
	}
	result := must[Result](t)(s.DeleteFolder(ctx, sp, "folder", preview.Version, alice))
	if len(logged) != 4 {
		t.Fatalf("logged %v", logged)
	}
	after := must[History](t)(s.History(ctx, sp, "", "", 0))
	if len(after.Commits) != len(before.Commits)+1 || after.Commits[0].Commit != result.Commit {
		t.Fatalf("not one commit: %+v", after)
	}
	if got := readText(t, s, sp, "folder/a.md", first.Commit); got != "alpha" {
		t.Fatalf("history = %q", got)
	}
	if _, err := s.Read(ctx, sp, "folder/a.md", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("file remains: %v", err)
	}
	if _, unv, err := s.Usage(sp); err != nil || unv != 0 {
		t.Fatalf("unversioned quota = %d, %v", unv, err)
	}
	_, err = s.DeleteFolder(ctx, sp, "folder", preview.Version, alice)
	wantErr(t, err, ErrNotFound)
}

func TestFolderDeleteRespectsPersonalFilesBoundary(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	sp.Kind = access.Private
	const wiki = "attachments/wiki.md"
	const personal = "attachments/.personal/reports/report.md"
	must[Result](t)(s.Put(ctx, sp, wiki, []byte("wiki"), "", alice, ""))
	latest := must[Result](t)(s.Put(ctx, sp, personal, []byte("personal"), "", alice, ""))
	s.SetRemovalBatch(func(_ access.Space, _ []string) error { return nil })

	_, err := s.PreviewFolderDeletion(ctx, sp, "attachments")
	wantErr(t, err, ErrInvalid)
	_, err = s.DeleteFolder(ctx, sp, "attachments", latest.Commit, alice)
	wantErr(t, err, ErrInvalid)
	readText(t, s, sp, wiki, "")
	readText(t, s, sp, personal, "")

	const reports = "attachments/.personal/reports"
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, reports))
	must[Result](t)(s.DeleteFolder(ctx, sp, reports, preview.Version, alice))
	_, err = s.Read(ctx, sp, personal, "")
	wantErr(t, err, ErrNotFound)
	readText(t, s, sp, wiki, "")
}

func TestFolderDeleteCommitFailureIsFailClosedAndRetryable(t *testing.T) {
	s, dir := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("a"), "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "folder/b.md", []byte("b"), "", alice, ""))
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	block := filepath.Join(sp.Dir(dir), pendingFile)
	var batches [][]string
	s.SetRemovalBatch(func(_ access.Space, paths []string) error {
		batches = append(batches, append([]string(nil), paths...))
		if len(batches) == 1 {
			return os.Mkdir(block, 0o700)
		}
		return nil
	})
	if _, err := s.DeleteFolder(ctx, sp, "folder", preview.Version, alice); err == nil {
		t.Fatal("commit unexpectedly succeeded")
	}
	if len(batches) != 1 || len(batches[0]) != 2 {
		t.Fatalf("logged batches = %v", batches)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, s, sp, "folder/a.md", ""); got != "a" {
		t.Fatalf("content = %q", got)
	}
	must[Result](t)(s.DeleteFolder(ctx, sp, "folder", preview.Version, alice))
	if len(batches) != 2 {
		t.Fatalf("retry batches = %v", batches)
	}
}

func TestFolderDeleteDetectsAnEditWhileWaitingForItsLock(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("a"), "", alice, ""))
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	reached, proceed := make(chan struct{}), make(chan struct{})
	s.beforeLock = func(access.Space) { s.beforeLock = nil; close(reached); <-proceed }
	done := make(chan error, 1)
	go func() { _, err := s.DeleteFolder(ctx, sp, "folder", preview.Version, alice); done <- err }()
	<-reached
	must[Result](t)(s.Put(ctx, sp, "folder/new.md", []byte("new"), "", alice, ""))
	close(proceed)
	wantErr(t, <-done, ErrConflict)
	if got := readText(t, s, sp, "folder/new.md", ""); got != "new" {
		t.Fatalf("content = %q", got)
	}
}

func TestFolderDeleteRejectsARecreatedFolderWithTheSameContents(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("a"), "", alice, ""))
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	must[Result](t)(s.Delete(ctx, sp, "folder/a.md", "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("a"), "", alice, ""))
	_, err := s.DeleteFolder(ctx, sp, "folder", preview.Version, alice)
	wantErr(t, err, ErrConflict)
}

func TestFolderDeleteLogFailureLeavesContentsAndAllowsRetry(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("a"), "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "folder/b.md", []byte("b"), "", alice, ""))
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	failure := errors.New("log unavailable")
	s.SetRemovalBatch(func(access.Space, []string) error { return failure })
	_, err := s.DeleteFolder(ctx, sp, "folder", preview.Version, alice)
	if !errors.Is(err, failure) {
		t.Fatalf("failure = %v", err)
	}
	if got := readText(t, s, sp, "folder/a.md", ""); got != "a" {
		t.Fatalf("content = %q", got)
	}
	s.SetRemovalBatch(func(access.Space, []string) error { return nil })
	must[Result](t)(s.DeleteFolder(ctx, sp, "folder", preview.Version, alice))
}
