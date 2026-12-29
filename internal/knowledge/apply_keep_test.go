package knowledge

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/secretscan"
)

func blocking(s *Store) {
	s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return secretscan.Block, nil })
}

func loggingRemovals(s *Store) *[]string {
	var logged []string
	s.SetRemovalLog(func(_ access.Space, name string) error {
		logged = append(logged, name)
		return nil
	})
	return &logged
}

func wantBytes(t *testing.T, s *Store, sp access.Space, name, want string) {
	t.Helper()
	if got, err := openBytes(t, s, sp, name, ""); err != nil || string(got) != want {
		t.Fatalf("%s reads back %d bytes, %v", name, len(got), err)
	}
}

func TestApplyKeepsAFileOutsideGitWhenItsNewNameIsRefused(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("old.zip", "", longText()), putOp("other.zip", "", "other"))
	logged := loggingRemovals(s)
	blocking(s)
	head := headOf(t, s, sp)

	res := apply(t, s, sp, delOp("old.zip", versionIn(t, s, sp, "old.zip")), putOp("new.py", "", longText()))

	wantRefused(t, res, "new.py", apierr.CodeUploadSecretFound)
	wantRefused(t, res, "old.zip", apierr.CodeDocKept)
	if headOf(t, s, sp) != head || res.Commit != "" {
		t.Fatal("a save that kept everything made a commit")
	}
	if len(*logged) != 0 {
		t.Fatalf("removal log = %v", *logged)
	}
	res = apply(t, s, sp, delOp("other.zip", versionIn(t, s, sp, "other.zip")))
	wantOutcome(t, res, "other.zip", OutcomeDeleted)
	wantBytes(t, s, sp, "old.zip", longText())
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs([]byte(longText()))) {
		t.Fatalf("objects = %v", got)
	}
}

func TestApplyDeletesAFileOutsideGitWhenNothingIsRefused(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("old.zip", "", "zip"), putOp("theirs.zip", "", "one"))
	theirs := versionIn(t, s, sp, "theirs.zip")
	apply(t, s, sp, putOp("theirs.zip", theirs, "two"))

	res := apply(t, s, sp, delOp("old.zip", versionIn(t, s, sp, "old.zip")), putOp("new.md", "", "new"),
		putOp("theirs.zip", theirs, "mine"))

	wantOutcome(t, res, "old.zip", OutcomeDeleted)
	wantOutcome(t, res, "new.md", OutcomeSaved)
	wantOutcome(t, res, "theirs.zip", OutcomeCopied)
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs([]byte("two"), []byte("mine"))) {
		t.Fatalf("objects = %v", got)
	}
}

func TestApplyKeepsAFileOutsideGitWhenTheCallerSaysSomethingWasNotSaved(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("a.zip", "", "zip"), putOp("a.md", "", "text"))
	zip, text := delOp("a.zip", versionIn(t, s, sp, "a.zip")), delOp("a.md", versionIn(t, s, sp, "a.md"))
	zip.Careful, text.Careful = true, true

	res := apply(t, s, sp, zip, text)

	wantRefused(t, res, "a.zip", apierr.CodeDocKept)
	wantOutcome(t, res, "a.md", OutcomeDeleted)
	wantBytes(t, s, sp, "a.zip", "zip")
}

func TestApplyKeepsEveryFileOfAChainWhoseLastNameIsRefused(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	last := longText()
	names := []string{"e.zip", "d.zip", "c.zip", "b.zip", "a.zip"}
	content := map[string]string{"e.zip": "e", "d.zip": "d", "c.zip": "c", "b.zip": "b", "a.zip": last}
	for _, name := range names {
		apply(t, s, sp, putOp(name, "", content[name]))
	}
	apply(t, s, sp, putOp("own.zip", "", "own"))
	head := headOf(t, s, sp)
	logged := loggingRemovals(s)
	ops := []Op{delOp("e.zip", versionIn(t, s, sp, "e.zip")), putOp("own.zip", versionIn(t, s, sp, "own.zip"), "rebuilt")}
	for i, name := range names[1:] {
		ops = append(ops, putOp(name, versionIn(t, s, sp, name), content[names[i]]))
	}
	blocking(s)

	res := apply(t, s, sp, append(ops, putOp("z.py", "", last))...)

	wantRefused(t, res, "z.py", apierr.CodeUploadSecretFound)
	for _, name := range names {
		wantRefused(t, res, name, apierr.CodeDocKept)
		if f := resultFor(t, res, name); f.Version != "" || f.Params["path"] != name {
			t.Fatalf("%s = %+v", name, f)
		}
		wantBytes(t, s, sp, name, content[name])
	}
	wantOutcome(t, res, "own.zip", OutcomeSaved)
	if headOf(t, s, sp) == head || len(*logged) != 0 {
		t.Fatalf("removal log = %v", *logged)
	}
	kept := [][]byte{[]byte("rebuilt")}
	for _, body := range content {
		kept = append(kept, []byte(body))
	}
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs(kept...)) {
		t.Fatalf("objects = %v, want %v", got, sortedOIDs(kept...))
	}
}

func TestApplyKeepsTheOldVersionsThatOnlyARefusedFileHolds(t *testing.T) {
	small, big := string(bytesOf(50, 's')), string(bytesOf(400, 'L'))
	for _, c := range []struct {
		name    string
		refused string
		kept    bool
	}{{"the same bytes", small, true}, {"other bytes", string(bytesOf(50, 't')), false}} {
		t.Run(c.name, func(t *testing.T) {
			s, dataDir := newStore(t, Options{LargeFileSize: 100})
			sp := writable(1)
			apply(t, s, sp, putOp("x.bin", "", "first"))
			apply(t, s, sp, putOp("x.bin", versionIn(t, s, sp, "x.bin"), small))
			version := versionIn(t, s, sp, "x.bin")
			ops := []Op{putOp("x.bin", version, big), putOp("a/../b.bin", "", c.refused), putOp("other.md", "", "saved")}
			ops[1].SHA256 = strings.ToUpper(oidOf([]byte(c.refused)))

			res := apply(t, s, sp, ops...)

			repo := must[*git.Repository](t)(git.PlainOpen(sp.Dir(dataDir)))
			for _, old := range []string{"first", small} {
				if inGit := repo.Storer.HasEncodedObject(plumbing.ComputeHash(plumbing.BlobObject, []byte(old))) == nil; inGit != c.kept {
					t.Fatalf("the old version of %d bytes is in git: %v, want %v", len(old), inGit, c.kept)
				}
			}
			wantOutcome(t, res, "other.md", OutcomeSaved)
			if !c.kept {
				wantOutcome(t, res, "x.bin", OutcomeSaved)
				return
			}
			wantRefused(t, res, "x.bin", apierr.CodeDocKept)
			if versionIn(t, s, sp, "x.bin") != version {
				t.Fatal("the file was replaced")
			}
		})
	}
}

func TestApplyReplacesAVersionedFileWhoseOldBytesARefusedFileHolds(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("a.py", "", "old"))
	refused := putOp("a/../b.py", "", "old")
	refused.SHA256 = oidOf([]byte("old"))

	res := apply(t, s, sp, putOp("a.py", versionIn(t, s, sp, "a.py"), "new"), refused)

	wantOutcome(t, res, "a.py", OutcomeSaved)
}

func TestApplyKeepsAFileUnderANumberedNameWhenItsPathIsTaken(t *testing.T) {
	for _, c := range []struct{ name, old, put, kept string }{
		{"by a folder", "x/a.zip", "x/a.zip/clean.md", "x/a (2).zip"},
		{"by its folder in another case", "Docs/in/a.zip", "docs/clean.md", "a (2).zip"},
		{"by the inner folder in another case", "docs/In/a.zip", "docs/in/clean.md", "docs/a (2).zip"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newStore(t, Options{})
			sp := writable(1)
			apply(t, s, sp, putOp(c.old, "", "zip"))
			logged := loggingRemovals(s)
			blocking(s)

			res := apply(t, s, sp, delOp(c.old, versionIn(t, s, sp, c.old)), putOp(c.put, "", "clean"), putOp("k.py", "", longText()))

			wantOutcome(t, res, c.put, OutcomeSaved)
			wantRefused(t, res, c.old, apierr.CodeDocKept)
			if f := resultFor(t, res, c.old); f.To != c.kept {
				t.Fatalf("kept as %q, want %q", f.To, c.kept)
			}
			wantBytes(t, s, sp, c.kept, "zip")
			if !slices.Equal(*logged, []string{c.old}) {
				t.Fatalf("removal log = %v", *logged)
			}
		})
	}
}

func TestApplyKeepsAFileWhoseNewNameIsRefusedBeforeItIsRead(t *testing.T) {
	s, _ := newStore(t, Options{MaxFileSize: 1000})
	sp := writable(1)
	apply(t, s, sp, putOp("old.zip", "", "zip"))

	res := apply(t, s, sp, delOp("old.zip", versionIn(t, s, sp, "old.zip")),
		Op{Kind: OpPut, Path: "new.zip", Content: io.LimitReader(bytes.NewReader(bytesOf(2000, 'x')), 2000)})

	wantRefused(t, res, "new.zip", apierr.CodeFileTooLarge)
	wantRefused(t, res, "old.zip", apierr.CodeDocKept)
	wantBytes(t, s, sp, "old.zip", "zip")
}
