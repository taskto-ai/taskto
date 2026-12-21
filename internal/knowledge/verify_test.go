package knowledge

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
)

func busyRepository(t *testing.T) (dataDir string, sp access.Space) {
	t.Helper()
	tick(t)
	s, dataDir := newStore(t, Options{})
	sp = writable(1)
	versions := map[string]string{}
	for i := range 6 {
		for _, name := range []string{"notes.md", "plans/q1.md", "song.mp3"} {
			r := must[Result](t)(s.Put(ctx, sp, name, fmt.Appendf(nil, "%s take %d", name, i), versions[name], alice, ""))
			versions[name] = r.Doc.Version
		}
	}
	return dataDir, sp
}

func copyOf(t *testing.T, dataDir string, sp access.Space) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(filepath.Join(dst, gitDir), os.DirFS(filepath.Join(sp.Dir(dataDir), gitDir))); err != nil {
		t.Fatal(err)
	}
	return dst
}

func commitsOf(t *testing.T, dir string) []*object.Commit {
	t.Helper()
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	iter, err := repo.Log(&git.LogOptions{From: head.Hash()})
	if err != nil {
		t.Fatal(err)
	}
	var out []*object.Commit
	if err := iter.ForEach(func(c *object.Commit) error { out = append(out, c); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func removeObject(t *testing.T, dir string, h plumbing.Hash) {
	t.Helper()
	p := filepath.Join(dir, gitDir, "objects", h.String()[:2], h.String()[2:])
	if err := os.Remove(p); err != nil {
		t.Fatalf("the object %s isn't loose: %v", h, err)
	}
}

func TestCheckCopyAcceptsACompleteCopy(t *testing.T) {
	dataDir, sp := busyRepository(t)
	if err := CheckCopy(ctx, copyOf(t, dataDir, sp), sp.Dir(dataDir)); err != nil {
		t.Fatal(err)
	}
}

func TestCheckCopyRefusesACopyMissingTheOldestCommitAndItsTree(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	commits := commitsOf(t, cp)
	oldest := commits[len(commits)-1]
	removeObject(t, cp, oldest.TreeHash)
	removeObject(t, cp, oldest.Hash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesAGapInTheMiddleOfTheHistory(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	commits := commitsOf(t, cp)
	removeObject(t, cp, commits[len(commits)/2].Hash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyMissingAnOldTreeWhoseCommitIsThere(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	commits := commitsOf(t, cp)
	removeObject(t, cp, commits[len(commits)-2].TreeHash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyMissingTheHeadsRootTree(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	removeObject(t, cp, commitsOf(t, cp)[0].TreeHash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyMissingABlobOfAnOldVersion(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	commits := commitsOf(t, cp)
	old := commits[len(commits)-1]
	tree, err := old.Tree()
	if err != nil {
		t.Fatal(err)
	}
	file, err := tree.File("notes.md")
	if err != nil {
		t.Fatal(err)
	}
	removeObject(t, cp, file.Hash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyMissingABlobOfTheHead(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	tree, err := commitsOf(t, cp)[0].Tree()
	if err != nil {
		t.Fatal(err)
	}
	file, err := tree.File("notes.md")
	if err != nil {
		t.Fatal(err)
	}
	removeObject(t, cp, file.Hash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyMissingATreeOfASubfolder(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	tree, err := commitsOf(t, cp)[0].Tree()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := tree.FindEntry("plans")
	if err != nil {
		t.Fatal(err)
	}
	removeObject(t, cp, entry.Hash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyMissingABlobInASubfolderOfAnOldVersion(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	commits := commitsOf(t, cp)
	tree, err := commits[len(commits)-2].Tree()
	if err != nil {
		t.Fatal(err)
	}
	file, err := tree.File("plans/q1.md")
	if err != nil {
		t.Fatal(err)
	}
	removeObject(t, cp, file.Hash)
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCheckLargeObjectsCountsAMissingBlobOfTheHeadAsBad(t *testing.T) {
	dataDir, sp := busyRepository(t)
	tree, err := commitsOf(t, sp.Dir(dataDir))[0].Tree()
	if err != nil {
		t.Fatal(err)
	}
	file, err := tree.File("notes.md")
	if err != nil {
		t.Fatal(err)
	}
	removeObject(t, sp.Dir(dataDir), file.Hash)
	got, err := CheckLargeObjects(ctx, dataDir, sp.WorkspaceID, sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bad == 0 {
		t.Fatalf("large objects = %+v, want the missing blob counted as bad", got)
	}
}

func TestCheckCopyRefusesACopyWithoutMainWhenTheLiveRepositoryHasIt(t *testing.T) {
	dataDir, sp := busyRepository(t)
	cp := copyOf(t, dataDir, sp)
	if err := os.Remove(filepath.Join(cp, gitDir, "refs", "heads", "main")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
	if err := CheckCopy(ctx, cp, cp); err != nil {
		t.Fatalf("a repository with no main branch at all: %v", err)
	}
}

func TestCheckCopyRefusesACopyWhoseLiveRepositoryIsGone(t *testing.T) {
	dataDir, sp := busyRepository(t)
	wantErr(t, CheckCopy(ctx, copyOf(t, dataDir, sp), filepath.Join(t.TempDir(), "gone")), ErrCopyUnsafe)
}

func TestCheckCopyRefusesACopyWhoseLargeFileBytesAreMissing(t *testing.T) {
	tick(t)
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "song.mp3", bytes.Repeat([]byte("x"), 100), "", alice, ""))
	cp := copyOf(t, dataDir, sp)
	if err := CheckCopy(ctx, cp, sp.Dir(dataDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(cp, gitDir, "lfs", "objects")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, CheckCopy(ctx, cp, sp.Dir(dataDir)), ErrCopyUnsafe)
}

func TestCopyProblemKeepsInputOutputErrorsApartFromMissingObjects(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		unsafe bool
	}{
		"missing object": {plumbing.ErrObjectNotFound, true},
		"missing file":   {&os.PathError{Op: "open", Path: "x", Err: syscall.ENOENT}, true},
		"damaged object": {errors.New("zlib: invalid checksum"), true},
		"input output":   {&os.PathError{Op: "read", Path: "x", Err: syscall.EIO}, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := copyProblem("object", tc.err)
			if errors.Is(got, ErrCopyUnsafe) != tc.unsafe || !errors.Is(got, tc.err) {
				t.Fatalf("copyProblem(%v) = %v, unsafe %v, want %v", tc.err, got, errors.Is(got, ErrCopyUnsafe), tc.unsafe)
			}
		})
	}
}
