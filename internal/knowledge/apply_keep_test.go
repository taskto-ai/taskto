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
	"taskto.ai/taskto/internal/quota"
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
	ops := []Op{delOp("a.zip", versionIn(t, s, sp, "a.zip")), delOp("a.md", versionIn(t, s, sp, "a.md"))}

	res := must[ApplyResult](t)(s.ApplyKeeping(ctx, sp, ops, Unsaved{Any: true}, cli, ""))

	wantRefused(t, res, "a.zip", apierr.CodeDocKept)
	wantOutcome(t, res, "a.md", OutcomeDeleted)
	wantBytes(t, s, sp, "a.zip", "zip")
}

func TestApplySavesAWriteBesideTheFileWhoseBytesWereNotSavedElsewhere(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("a.zip", "", "a"), putOp("b.zip", "", "b"), putOp("own.zip", "", "own"))
	logged := loggingRemovals(s)
	ops := []Op{putOp("b.zip", versionIn(t, s, sp, "b.zip"), "new"), putOp("own.zip", versionIn(t, s, sp, "own.zip"), "rebuilt"), putOp("b (2).zip", "", "taken")}

	res := must[ApplyResult](t)(s.ApplyKeeping(ctx, sp, ops, Unsaved{Any: true, Sums: []string{oidOf([]byte("b"))}}, cli, ""))

	wantOutcome(t, res, "own.zip", OutcomeSaved)
	beside := wantOutcome(t, res, "b.zip", OutcomeCopied)
	if beside.To != "b (3).zip" || beside.Code != apierr.CodeDocKept || beside.Version != versionIn(t, s, sp, "b (3).zip") {
		t.Fatalf("b.zip = %+v", beside)
	}
	for name, want := range map[string]string{"a.zip": "a", "b.zip": "b", "b (2).zip": "taken", "b (3).zip": "new", "own.zip": "rebuilt"} {
		wantBytes(t, s, sp, name, want)
	}
	if len(*logged) != 0 {
		t.Fatalf("removal log = %v", *logged)
	}
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs([]byte("a"), []byte("b"), []byte("new"), []byte("taken"), []byte("rebuilt")); !slices.Equal(got, want) {
		t.Fatalf("objects = %v, want %v", got, want)
	}
}

func TestApplyKeepsEveryFileOfAChainThatCannotBeSavedBeside(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	deep := strings.Repeat(strings.Repeat("d", 200)+"/", 5)
	long := func(letter string) string { return deep + strings.Repeat(letter, 1024-len(deep)-4) + ".zip" }
	a, b, c := long("a"), long("b"), long("c")
	apply(t, s, sp, putOp(a, "", "a"), putOp(b, "", "b"), putOp(c, "", "c"))
	head := headOf(t, s, sp)
	ops := []Op{putOp(b, versionIn(t, s, sp, b), "a"), putOp(c, versionIn(t, s, sp, c), "b"), delOp(a, versionIn(t, s, sp, a))}

	res := must[ApplyResult](t)(s.ApplyKeeping(ctx, sp, ops, Unsaved{Any: true, Sums: []string{oidOf([]byte("c"))}}, cli, ""))

	for name, want := range map[string]string{a: "a", b: "b", c: "c"} {
		wantRefused(t, res, name, apierr.CodeDocKept)
		if f := resultFor(t, res, name); f.Version != "" || f.To != "" {
			t.Fatalf("%+v", f)
		}
		wantBytes(t, s, sp, name, want)
	}
	if headOf(t, s, sp) != head {
		t.Fatal("a save that kept everything made a commit")
	}
}

func TestApplyKeepsAFileInAFolderAboveWhenItsNumberedNameIsTooLong(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	deep := strings.Repeat(strings.Repeat("d", 200)+"/", 4)
	old := "Docs/" + deep
	old += strings.Repeat("f", 1024-len(old)-4) + ".zip"
	apply(t, s, sp, putOp(old, "", "zip"))
	blocking(s)

	res := apply(t, s, sp, delOp(old, versionIn(t, s, sp, old)), putOp("docs/"+deep+"n.md", "", "clean"), putOp("k.py", "", longText()))

	wantRefused(t, res, old, apierr.CodeDocKept)
	wantBytes(t, s, sp, resultFor(t, res, old).To, "zip")
}

func TestApplyLeavesTheReasonOfAWriteThatWasRefusedByItself(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("a.zip", "", "a"))
	s.SetQuota(func(_ access.Space, n int64) (func(), error) {
		if n > 2*changeOverhead {
			return nil, &quota.Error{Scope: quota.ScopeWorkspace, Limit: 1, Used: 1}
		}
		return nil, nil
	})

	res := must[ApplyResult](t)(s.ApplyKeeping(ctx, sp, []Op{putOp("a.zip", versionIn(t, s, sp, "a.zip"), string(bytesOf(4*changeOverhead, 'n')))}, Unsaved{Any: true, Sums: []string{oidOf([]byte("a"))}}, cli, ""))

	wantRefused(t, res, "a.zip", apierr.CodeQuotaWorkspace)
	wantBytes(t, s, sp, "a.zip", "a")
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
			if f := wantOutcome(t, res, "x.bin", OutcomeCopied); f.Code != apierr.CodeDocKept || f.To != "x (2).bin" {
				t.Fatalf("x.bin = %+v", f)
			}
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

func TestAFileKeptBesideANewVersionCountsAgainstTheLimits(t *testing.T) {
	old, fresh := bytesOf(100000, 'B'), bytesOf(100000, 'n')
	for name, limits := range map[string]struct {
		cap, quota int64
		code       apierr.Code
	}{
		"room for both":      {1 << 20, 1 << 20, ""},
		"a full quota":       {1 << 20, 130000, apierr.CodeQuotaWorkspace},
		"a full unversioned": {130000, 1 << 20, apierr.CodeKnowledgeFull},
	} {
		t.Run(name, func(t *testing.T) {
			s, dataDir := newStore(t, Options{MaxUnversionedSize: limits.cap})
			sp := writable(1)
			apply(t, s, sp, putOp("b.zip", "", string(old)))
			s.SetQuota(func(_ access.Space, n int64) (func(), error) {
				if _, stored, _, _, _ := s.Kept(sp); stored+n > limits.quota {
					return nil, &quota.Error{Scope: quota.ScopeWorkspace, Limit: limits.quota, Used: stored}
				}
				return nil, nil
			})

			res := must[ApplyResult](t)(s.ApplyKeeping(ctx, sp, []Op{putOp("b.zip", versionIn(t, s, sp, "b.zip"), string(fresh))}, Unsaved{Any: true, Sums: []string{oidOf(old)}}, cli, ""))

			wantBytes(t, s, sp, "b.zip", string(old))
			objects := 1
			if limits.code == "" {
				wantOutcome(t, res, "b.zip", OutcomeCopied)
				objects = 2
			} else {
				wantRefused(t, res, "b.zip", limits.code)
			}
			if got := len(objectsOnDisk(t, dataDir, sp)); got != objects {
				t.Fatalf("%d files outside git, want %d", got, objects)
			}
		})
	}
}

func TestApplyDeletesAFileOutsideGitWhenOnlyOtherBytesWait(t *testing.T) {
	for name, tc := range map[string]struct {
		waits string
		want  Outcome
	}{"its own bytes": {"a", OutcomeRefused}, "other bytes": {"b", OutcomeDeleted}} {
		t.Run(name, func(t *testing.T) {
			s, _ := newStore(t, Options{})
			sp := writable(1)
			apply(t, s, sp, putOp("a.zip", "", "a"))
			res := must[ApplyResult](t)(s.ApplyKeeping(ctx, sp, []Op{delOp("a.zip", versionIn(t, s, sp, "a.zip"))}, Unsaved{Sums: []string{oidOf([]byte(tc.waits))}}, cli, ""))
			wantOutcome(t, res, "a.zip", tc.want)
		})
	}
}

func TestANumberedCopyThatTheSameSaveChangesIsNotTakenForTheVersionBeside(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	apply(t, s, sp, putOp("b.zip", "", "one"), putOp("b (2).zip", "", "two"))
	apply := must[ApplyResult](t)
	res := apply(s.ApplyKeeping(ctx, sp, []Op{
		putOp("b.zip", versionIn(t, s, sp, "b.zip"), "new"), putOp("b (2).zip", versionIn(t, s, sp, "b (2).zip"), "new"),
	}, Unsaved{Any: true, Sums: []string{oidOf([]byte("one")), oidOf([]byte("two"))}}, cli, ""))
	wantBytes(t, s, sp, "b.zip", "one")
	wantBytes(t, s, sp, "b (2).zip", "two")
	for _, f := range res.Files {
		wantBytes(t, s, sp, f.To, "new")
	}
}
