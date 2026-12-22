package knowledge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"strings"
	"sync"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

var cli = Author{Name: "Alice", Email: "alice@example.com", Agent: "Claude Code"}

func putOp(name, base, content string) Op {
	return Op{Kind: OpPut, Path: name, Base: base, Content: strings.NewReader(content)}
}

func delOp(name, base string) Op { return Op{Kind: OpDelete, Path: name, Base: base} }

func moveOp(from, to, base string) Op { return Op{Kind: OpMove, From: from, Path: to, Base: base} }

func versionIn(t *testing.T, s *Store, sp access.Space, name string) string {
	t.Helper()
	return must[Doc](t)(s.Read(ctx, sp, name, "")).Version
}

func apply(t *testing.T, s *Store, sp access.Space, ops ...Op) ApplyResult {
	t.Helper()
	return must[ApplyResult](t)(s.Apply(ctx, sp, ops, cli, ""))
}

func resultFor(t *testing.T, res ApplyResult, name string) FileResult {
	t.Helper()
	for _, f := range res.Files {
		if f.Path == name {
			return f
		}
	}
	t.Fatalf("no result for %s in %+v", name, res.Files)
	return FileResult{}
}

func wantOutcome(t *testing.T, res ApplyResult, name string, want Outcome) FileResult {
	t.Helper()
	f := resultFor(t, res, name)
	if f.Outcome != want {
		t.Fatalf("%s: outcome = %q (code %q), want %q", name, f.Outcome, f.Code, want)
	}
	return f
}

func wantRefused(t *testing.T, res ApplyResult, name string, code apierr.Code) {
	t.Helper()
	if f := wantOutcome(t, res, name, OutcomeRefused); f.Code != code {
		t.Fatalf("%s: code = %q, want %q", name, f.Code, code)
	}
}

func headOf(t *testing.T, s *Store, sp access.Space) string {
	t.Helper()
	return must[string](t)(s.Head(ctx, sp))
}

func exists(s *Store, sp access.Space, name string) bool {
	_, err := s.Read(ctx, sp, name, "")
	return err == nil
}

func TestApplySavesWhatTheCopyChangedAndTheSpaceDidNot(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "report.md", []byte("one"), "", alice, "")).Doc.Version
	before := headOf(t, s, sp)

	res := apply(t, s, sp, putOp("report.md", v1, "two"))

	f := wantOutcome(t, res, "report.md", OutcomeSaved)
	if res.Commit == "" || res.Commit == before || headOf(t, s, sp) != res.Commit {
		t.Fatalf("commit = %q, head %q, before %q", res.Commit, headOf(t, s, sp), before)
	}
	if got := readText(t, s, sp, "report.md", ""); got != "two" {
		t.Fatalf("report.md = %q", got)
	}
	if f.Version != versionIn(t, s, sp, "report.md") {
		t.Fatalf("version = %q", f.Version)
	}
	h := must[History](t)(s.History(ctx, sp, "", "", 1))
	if c := h.Commits[0]; c.Agent != "Claude Code" || c.Author.Email != "alice@example.com" {
		t.Fatalf("commit = %+v", c)
	}
}

func TestApplyDeletesWhatTheCopyRemovedAndTheSpaceDidNotChange(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "gone.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "stay.md", []byte("x"), "", alice, ""))

	res := apply(t, s, sp, delOp("gone.md", v1))

	wantOutcome(t, res, "gone.md", OutcomeDeleted)
	if exists(s, sp, "gone.md") || !exists(s, sp, "stay.md") {
		t.Fatal("the wrong files are left")
	}
}

func TestApplyWithNothingToSaveMakesNoCommit(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("x"), "", alice, ""))
	before := headOf(t, s, sp)
	var commits, changes int
	s.OnCommit(func(access.Space, []Change) { commits++ })
	s.OnChange(func(access.Space) { changes++ })

	res := apply(t, s, sp)

	if res.Commit != "" || len(res.Files) != 0 || headOf(t, s, sp) != before || commits != 0 || changes != 0 {
		t.Fatalf("an empty save changed something: %+v, commits %d, changes %d", res, commits, changes)
	}
}

func TestApplyLeavesTheNewerVersionWhenTheCopyChangedItTheSameWay(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("theirs"), v1, bob, ""))
	before := headOf(t, s, sp)

	res := apply(t, s, sp, putOp("a.md", v1, "theirs"))

	wantOutcome(t, res, "a.md", OutcomeUnchanged)
	if res.Commit != "" || headOf(t, s, sp) != before {
		t.Fatalf("an identical change made a commit: %q", res.Commit)
	}
}

func TestApplySavesADifferentChangeBesideTheNewerVersionNumberedAsUploadsAre(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "docs/report.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "docs/report.md", []byte("theirs"), v1, bob, ""))

	res := apply(t, s, sp, putOp("docs/report.md", v1, "mine"))

	f := wantOutcome(t, res, "docs/report.md", OutcomeCopied)
	if f.To != "docs/report (2).md" || f.Version == "" {
		t.Fatalf("result = %+v", f)
	}
	if readText(t, s, sp, "docs/report.md", "") != "theirs" || readText(t, s, sp, "docs/report (2).md", "") != "mine" {
		t.Fatal("the newer version was overwritten, or the copy isn't beside it")
	}

	res = apply(t, s, sp, putOp("docs/report.md", v1, "mine again"))
	if f := wantOutcome(t, res, "docs/report.md", OutcomeCopied); f.To != "docs/report (3).md" {
		t.Fatalf("the next copy went to %q", f.To)
	}
}

func TestApplyKeepsAFileTheSpaceChangedAndTheCopyRemoved(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("theirs"), v1, bob, ""))
	before := headOf(t, s, sp)

	res := apply(t, s, sp, delOp("a.md", v1))

	wantOutcome(t, res, "a.md", OutcomeKept)
	if res.Commit != "" || headOf(t, s, sp) != before || readText(t, s, sp, "a.md", "") != "theirs" {
		t.Fatal("a file the space changed was deleted")
	}
}

func TestApplyWritesAgainAFileTheSpaceDeletedAndTheCopyChanged(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Delete(ctx, sp, "a.md", v1, bob, ""))

	res := apply(t, s, sp, putOp("a.md", v1, "mine"))

	wantOutcome(t, res, "a.md", OutcomeRestored)
	if readText(t, s, sp, "a.md", "") != "mine" {
		t.Fatal("the copy's version wasn't written back")
	}
}

func TestApplyAddsANewFileAndNumbersOneWhosePathWasTaken(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	res := apply(t, s, sp, putOp("new.md", "", "fresh"), putOp("folder/deep.md", "", "deep"))
	wantOutcome(t, res, "new.md", OutcomeSaved)
	wantOutcome(t, res, "folder/deep.md", OutcomeSaved)

	must[Result](t)(s.Put(ctx, sp, "taken.md", []byte("theirs"), "", bob, ""))
	res = apply(t, s, sp, putOp("taken.md", "", "mine"))
	if f := wantOutcome(t, res, "taken.md", OutcomeCopied); f.To != "taken (2).md" {
		t.Fatalf("result = %+v", f)
	}
	if readText(t, s, sp, "taken.md", "") != "theirs" || readText(t, s, sp, "taken (2).md", "") != "mine" {
		t.Fatal("a taken path was overwritten")
	}

	res = apply(t, s, sp, putOp("taken.md", "", "theirs"))
	wantOutcome(t, res, "taken.md", OutcomeUnchanged)
	if res.Commit != "" {
		t.Fatal("adding what is already there made a commit")
	}
}

func TestApplyDecidesOnTheTreeItCommitsOnNotOnAnEarlierRead(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	s.beforeLock = func(access.Space) {
		s.beforeLock = nil
		must[Result](t)(s.Put(ctx, sp, "a.md", []byte("the person's edit"), v1, bob, ""))
	}

	res := apply(t, s, sp, putOp("a.md", v1, "the agent's edit"))

	if f := wantOutcome(t, res, "a.md", OutcomeCopied); f.To != "a (2).md" {
		t.Fatalf("result = %+v", f)
	}
	if readText(t, s, sp, "a.md", "") != "the person's edit" {
		t.Fatal("an edit made after the copy was read was overwritten")
	}
}

func TestApplyRefusesBadNamesAndStillSavesTheRest(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "old.md", []byte("one"), "", alice, "")).Doc.Version
	long := strings.Repeat("n", MaxNameLen+1) + ".md"

	res := apply(t, s, sp,
		putOp("../escape.md", "", "x"),
		putOp(".git/config", "", "x"),
		putOp("notes/.GIT/x.md", "", "x"),
		putOp(".taskto/state", "", "x"),
		putOp(long, "", "x"),
		putOp("/absolute.md", "", "x"),
		delOp("../old.md", v1),
		putOp("good.md", "", "good"),
	)

	wantRefused(t, res, "../escape.md", apierr.CodeDocNameInvalid)
	wantRefused(t, res, ".git/config", apierr.CodeDocNameInvalid)
	wantRefused(t, res, "notes/.GIT/x.md", apierr.CodeDocNameInvalid)
	wantRefused(t, res, ".taskto/state", apierr.CodeDocNameInvalid)
	wantRefused(t, res, long, apierr.CodeDocNameTooLong)
	wantRefused(t, res, "/absolute.md", apierr.CodeDocNameInvalid)
	wantRefused(t, res, "../old.md", apierr.CodeDocNameInvalid)
	wantOutcome(t, res, "good.md", OutcomeSaved)
	if readText(t, s, sp, "good.md", "") != "good" || !exists(s, sp, "old.md") {
		t.Fatal("the rest of the save didn't land")
	}
	if res.Commit == "" {
		t.Fatal("no commit for the good change")
	}
}

func TestApplyRefusesAQuotaOverrunAndStillSavesTheRest(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	s.SetQuota(func(_ access.Space, adding int64) (func(), error) {
		if adding > 1500 {
			return nil, &quota.Error{Scope: quota.ScopeUser, Limit: 1500, Used: 400}
		}
		return nil, nil
	})

	res := apply(t, s, sp, putOp("big.md", "", strings.Repeat("x", 800)), putOp("small.md", "", "small"))

	wantRefused(t, res, "big.md", apierr.CodeQuotaUser)
	wantOutcome(t, res, "small.md", OutcomeSaved)
	if exists(s, sp, "big.md") || !exists(s, sp, "small.md") {
		t.Fatal("the quota refusal didn't leave out exactly the big file")
	}
}

func TestApplyReservesTheQuotaOfEachFileAgainstTheOthersOfTheSave(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	var held int64
	s.SetQuota(func(_ access.Space, adding int64) (func(), error) {
		if held+adding > 3000 {
			return nil, &quota.Error{Scope: quota.ScopeWorkspace, Limit: 3000, Used: held}
		}
		held += adding
		return func() {}, nil
	})

	res := apply(t, s, sp, putOp("a.md", "", strings.Repeat("a", 1500)), putOp("b.md", "", strings.Repeat("b", 1500)))

	wantOutcome(t, res, "a.md", OutcomeSaved)
	wantRefused(t, res, "b.md", apierr.CodeQuotaWorkspace)
}

func TestApplyAsksNoQuotaForDeletesAndMoves(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	a := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("same"), "", alice, "")).Doc.Version
	b := must[Result](t)(s.Put(ctx, sp, "b.md", []byte("other"), "", alice, "")).Doc.Version
	var asked int
	s.SetQuota(func(access.Space, int64) (func(), error) {
		asked++
		return nil, &quota.Error{Scope: quota.ScopeUser, Limit: 1, Used: 1}
	})

	res := apply(t, s, sp, delOp("b.md", b), delOp("a.md", a), putOp("moved/a.md", "", "same"))

	wantOutcome(t, res, "b.md", OutcomeDeleted)
	wantOutcome(t, res, "a.md", OutcomeMoved)
	if asked != 0 {
		t.Fatalf("a delete or a move asked the quota %d times", asked)
	}
}

func TestApplyRefusesAWhiteboardThatIsNotOneAndStillSavesTheRest(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)

	res := apply(t, s, sp, putOp("plan.whiteboard.json", "", `{"nope":1}`), putOp("a.md", "", "a"))

	wantRefused(t, res, "plan.whiteboard.json", apierr.CodeWhiteboardInvalid)
	wantOutcome(t, res, "a.md", OutcomeSaved)
	if exists(s, sp, "plan.whiteboard.json") {
		t.Fatal("a file that is not a whiteboard was saved under a whiteboard's name")
	}

	valid := `{"version":1,"shapes":[]}`
	res = apply(t, s, sp, putOp("ok.whiteboard.json", "", valid))
	wantOutcome(t, res, "ok.whiteboard.json", OutcomeSaved)
}

func TestApplyRecordsDeletesAndMovesInTheRemovalLogAndNothingElse(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	var logged []string
	s.SetRemovalLog(func(_ access.Space, name string) error {
		logged = append(logged, name)
		return nil
	})
	a := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	b := must[Result](t)(s.Put(ctx, sp, "b.md", []byte("two"), "", alice, "")).Doc.Version
	c := must[Result](t)(s.Put(ctx, sp, "c.md", []byte("three"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "c.md", []byte("theirs"), c, bob, ""))

	apply(t, s, sp, delOp("a.md", a), moveOp("b.md", "moved.md", b), delOp("c.md", c), putOp("new.md", "", "new"))

	if len(logged) != 2 || logged[0] != "a.md" || logged[1] != "b.md" {
		t.Fatalf("removal log = %v", logged)
	}
}

func TestApplyDetectsAMoveByContentSoTheVersionFollowsIt(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "old/name.md", []byte("the same text"), "", alice, "")).Doc.Version
	before := headOf(t, s, sp)

	res := apply(t, s, sp, delOp("old/name.md", v1), putOp("new/name.md", "", "the same text"))

	f := wantOutcome(t, res, "old/name.md", OutcomeMoved)
	if f.To != "new/name.md" || f.Version != v1 || len(res.Files) != 1 {
		t.Fatalf("result = %+v", res.Files)
	}
	if exists(s, sp, "old/name.md") || versionIn(t, s, sp, "new/name.md") != v1 {
		t.Fatal("the file didn't move with its version")
	}
	ch := must[Diff](t)(s.Changes(ctx, sp, before))
	if len(ch.Changes) != 2 {
		t.Fatalf("changes = %+v", ch.Changes)
	}
	if h := must[History](t)(s.History(ctx, sp, "", "", 2)); h.Commits[0].Message != "Save changes" || h.Commits[1].Commit != before {
		t.Fatalf("history = %+v", h.Commits)
	}
}

func TestApplyDoesNotTakeDifferentContentForAMove(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version

	res := apply(t, s, sp, delOp("a.md", v1), putOp("b.md", "", "two"))

	wantOutcome(t, res, "a.md", OutcomeDeleted)
	wantOutcome(t, res, "b.md", OutcomeSaved)
}

func TestApplyDoesNotMoveAFileThatChangedInTheSpace(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("theirs"), v1, bob, ""))

	res := apply(t, s, sp, delOp("a.md", v1), putOp("b.md", "", "one"))

	wantOutcome(t, res, "a.md", OutcomeKept)
	wantOutcome(t, res, "b.md", OutcomeSaved)
	if readText(t, s, sp, "a.md", "") != "theirs" || readText(t, s, sp, "b.md", "") != "one" {
		t.Fatal("the file the space changed was moved away")
	}
}

func TestApplyMovesAnUnversionedFileWithoutCopyingItsBytesAgain(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	data := bytesOf(300, 'z')
	v1 := must[Result](t)(s.PutFile(ctx, sp, "old.zip", bytes.NewReader(data), "", alice, "")).Doc.Version
	var asked int
	s.SetQuota(func(access.Space, int64) (func(), error) {
		asked++
		return nil, nil
	})

	res := apply(t, s, sp, delOp("old.zip", v1), Op{Kind: OpPut, Path: "dir/new.zip", Content: bytes.NewReader(data)})

	if f := wantOutcome(t, res, "old.zip", OutcomeMoved); f.Version != v1 {
		t.Fatalf("version = %q, want %q", f.Version, v1)
	}
	if got := objectsOnDisk(t, dataDir, sp); len(got) != 1 || got[0] != oidOf(data) {
		t.Fatalf("objects = %v", got)
	}
	if got, err := openBytes(t, s, sp, "dir/new.zip", ""); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the moved file reads back %d bytes, %v", len(got), err)
	}
	if asked != 0 {
		t.Fatalf("a move asked the quota %d times", asked)
	}
}

func TestApplyDoesNotMoveBetweenAVersionedAndAnUnversionedName(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	data := bytesOf(40, 'a')
	v1 := must[Result](t)(s.PutFile(ctx, sp, "notes.txt", bytes.NewReader(data), "", alice, "")).Doc.Version

	res := apply(t, s, sp, delOp("notes.txt", v1), Op{Kind: OpPut, Path: "notes.zip", Content: bytes.NewReader(data)})

	wantOutcome(t, res, "notes.txt", OutcomeDeleted)
	wantOutcome(t, res, "notes.zip", OutcomeSaved)
	if doc := must[Doc](t)(s.Read(ctx, sp, "notes.zip", "")); doc.Versioned {
		t.Fatal("a zip file is versioned")
	}
}

func TestApplyAnExplicitMoveFollowsTheTableToo(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	other := must[Result](t)(s.Put(ctx, sp, "c.md", []byte("three"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "taken.md", []byte("theirs"), "", bob, ""))
	must[Result](t)(s.Put(ctx, sp, "c.md", []byte("changed"), other, bob, ""))

	res := apply(t, s, sp,
		moveOp("a.md", "taken.md", v1),
		moveOp("c.md", "c2.md", other),
		moveOp("missing.md", "m.md", v1),
		moveOp("taken.md", "taken.md", v1),
		moveOp("taken.md", "x.zip", v1),
		Op{Kind: OpMove, From: "taken.md", Path: "y.md"},
	)

	if f := wantOutcome(t, res, "a.md", OutcomeMoved); f.To != "taken (2).md" {
		t.Fatalf("result = %+v", f)
	}
	wantRefused(t, res, "c.md", apierr.CodeDocChanged)
	wantRefused(t, res, "missing.md", apierr.CodeDocDeleted)
	if readText(t, s, sp, "taken.md", "") != "theirs" || readText(t, s, sp, "taken (2).md", "") != "one" || exists(s, sp, "a.md") {
		t.Fatal("the move overwrote a taken path, or left the source")
	}
}

func TestApplyRefusesAMoveThatChangesWhetherAFileIsKeptOutsideGit(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version

	res := apply(t, s, sp, moveOp("a.md", "a.zip", v1), moveOp("a.md", "a.md", v1))

	wantRefused(t, res, "a.md", apierr.CodeDocMoveKind)
	if res.Commit != "" || !exists(s, sp, "a.md") {
		t.Fatal("a refused move changed something")
	}
}

func TestApplyKeepsLargeFilesUnversioned(t *testing.T) {
	s, dataDir := newStore(t, Options{LargeFileSize: 100})
	sp := writable(1)
	data := bytesOf(500, 'b')

	res := apply(t, s, sp,
		Op{Kind: OpPut, Path: "big.bin", Content: bytes.NewReader(data)},
		Op{Kind: OpPut, Path: "movie.mp4", Content: strings.NewReader("tiny")},
		putOp("small.bin", "", "small"),
	)

	for _, name := range []string{"big.bin", "movie.mp4", "small.bin"} {
		wantOutcome(t, res, name, OutcomeSaved)
	}
	if doc := must[Doc](t)(s.Read(ctx, sp, "big.bin", "")); doc.Versioned || doc.Size != 500 {
		t.Fatalf("big.bin = %+v", doc.Entry)
	}
	if doc := must[Doc](t)(s.Read(ctx, sp, "movie.mp4", "")); doc.Versioned {
		t.Fatalf("movie.mp4 = %+v", doc.Entry)
	}
	if doc := must[Doc](t)(s.Read(ctx, sp, "small.bin", "")); !doc.Versioned {
		t.Fatalf("small.bin = %+v", doc.Entry)
	}
	if got, err := openBytes(t, s, sp, "big.bin", ""); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("big.bin reads back %d bytes, %v", len(got), err)
	}
	if got := objectsOnDisk(t, dataDir, sp); len(got) != 2 {
		t.Fatalf("objects on disk = %v", got)
	}
}

func TestApplyTakesTheOldVersionsOfAFileThatBecomesUnversionedOutOfHistory(t *testing.T) {
	s, dataDir := newStore(t, Options{LargeFileSize: 100})
	sp := writable(1)
	small := bytesOf(50, 's')
	v1 := must[Result](t)(s.PutFile(ctx, sp, "x.bin", bytes.NewReader(small), "", alice, "")).Doc.Version
	big := bytesOf(400, 'L')

	res := apply(t, s, sp, Op{Kind: OpPut, Path: "x.bin", Base: v1, Content: bytes.NewReader(big)})

	wantOutcome(t, res, "x.bin", OutcomeSaved)
	if doc := must[Doc](t)(s.Read(ctx, sp, "x.bin", "")); doc.Versioned {
		t.Fatal("a file over the large limit is versioned")
	}
	if got := objectsOnDisk(t, dataDir, sp); len(got) != 1 || got[0] != oidOf(big) {
		t.Fatalf("objects = %v", got)
	}
	if h := must[History](t)(s.History(ctx, sp, "x.bin", "", 0)); len(h.Commits) != 2 {
		t.Fatalf("commits = %d", len(h.Commits))
	}
	repo, err := git.PlainOpen(sp.Dir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if repo.Storer.HasEncodedObject(plumbing.ComputeHash(plumbing.BlobObject, small)) == nil {
		t.Fatal("the old small version is still in the history")
	}
}

func TestApplyMakesOneCommitForSeveralChangesAndTellsTheHooksOnce(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	a := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("a"), "", alice, "")).Doc.Version
	b := must[Result](t)(s.Put(ctx, sp, "b.md", []byte("b"), "", alice, "")).Doc.Version
	c := must[Result](t)(s.Put(ctx, sp, "c.md", []byte("c"), "", alice, "")).Doc.Version
	before := headOf(t, s, sp)
	var mu sync.Mutex
	var commits [][]Change
	var changes int
	s.OnCommit(func(_ access.Space, ch []Change) {
		mu.Lock()
		defer mu.Unlock()
		commits = append(commits, ch)
	})
	s.OnChange(func(access.Space) { changes++ })

	res := must[ApplyResult](t)(s.Apply(ctx, sp, []Op{
		putOp("a.md", a, "a2"), delOp("b.md", b), moveOp("c.md", "d.md", c),
		putOp("e.md", "", "e"), putOp("f.md", "", "f"),
	}, cli, "Save the agent's work"))

	if len(res.Files) != 5 {
		t.Fatalf("files = %+v", res.Files)
	}
	h := must[History](t)(s.History(ctx, sp, "", "", 2))
	if h.Commits[0].Commit != res.Commit || h.Commits[1].Commit != before || h.Commits[0].Message != "Save the agent's work" {
		t.Fatalf("history = %+v", h.Commits)
	}
	if len(commits) != 1 || changes != 1 {
		t.Fatalf("hooks: %d commits, %d changes", len(commits), changes)
	}
	got := map[string]string{}
	for _, ch := range commits[0] {
		got[ch.Path] = ch.Version
	}
	if len(got) != 6 || got["b.md"] != "" || got["c.md"] != "" || got["d.md"] != c || got["a.md"] == "" {
		t.Fatalf("changes = %v", got)
	}
	if exists(s, sp, "b.md") || exists(s, sp, "c.md") || readText(t, s, sp, "d.md", "") != "c" || readText(t, s, sp, "a.md", "") != "a2" {
		t.Fatal("the save didn't land whole")
	}
}

func TestApplyRefusesAPathListedTwice(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version

	res := must[ApplyResult](t)(s.Apply(ctx, sp, []Op{putOp("a.md", v1, "first"), putOp("a.md", v1, "second"), delOp("a.md", v1)}, cli, ""))

	if got := res.Files[0].Outcome; got != OutcomeSaved {
		t.Fatalf("first = %q", got)
	}
	for _, f := range res.Files[1:] {
		if f.Outcome != OutcomeRefused || f.Code != apierr.CodeDocConflict {
			t.Fatalf("a repeated path = %+v", f)
		}
	}
	if readText(t, s, sp, "a.md", "") != "first" {
		t.Fatal("a repeated path was applied")
	}
}

func TestApplyRefusesWhatIsNotWhatItsHashSaysAndAFileOverTheLimit(t *testing.T) {
	s, _ := newStore(t, Options{MaxFileSize: 100, LargeFileSize: 50})
	sp := writable(1)
	good := oidOf([]byte("hello"))

	res := apply(t, s, sp,
		Op{Kind: OpPut, Path: "ok.md", Content: strings.NewReader("hello"), SHA256: strings.ToUpper(good)},
		Op{Kind: OpPut, Path: "bad.md", Content: strings.NewReader("hello"), SHA256: oidOf([]byte("other"))},
		Op{Kind: OpPut, Path: "huge.bin", Content: bytes.NewReader(bytesOf(500, 'h'))},
		Op{Kind: OpPut, Path: "long.md", Content: strings.NewReader(strings.Repeat("m", 60))},
		Op{Kind: OpPut, Path: "nothing.md"},
		Op{Kind: OpDelete, Path: "gone.md"},
		Op{Kind: "rename", Path: "x.md"},
	)

	wantOutcome(t, res, "ok.md", OutcomeSaved)
	wantRefused(t, res, "bad.md", apierr.CodeBadRequest)
	wantRefused(t, res, "huge.bin", apierr.CodeFileTooLarge)
	wantRefused(t, res, "long.md", apierr.CodeFileTooLarge)
	wantRefused(t, res, "nothing.md", apierr.CodeBadRequest)
	wantRefused(t, res, "gone.md", apierr.CodeBadRequest)
	wantRefused(t, res, "x.md", apierr.CodeBadRequest)
	if exists(s, sp, "bad.md") || exists(s, sp, "huge.bin") {
		t.Fatal("a refused file was saved")
	}
}

func TestApplyRefusesAFolderDeleteAndAFileInTheWayOfAPath(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "dir/a.md", []byte("a"), "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "file.md", []byte("f"), "", alice, ""))
	v := versionIn(t, s, sp, "file.md")

	res := apply(t, s, sp, delOp("dir", v), putOp("file.md/inner.md", "", "x"), putOp("ok.md", "", "ok"))

	wantRefused(t, res, "dir", apierr.CodeDocDeleteFolder)
	wantRefused(t, res, "file.md/inner.md", apierr.CodeDocPathTaken)
	wantOutcome(t, res, "ok.md", OutcomeSaved)
}

func TestApplyBesideCopyKeepsNamesInsideTheLimit(t *testing.T) {
	cases := []struct{ name, want string }{
		{"report.md", "report (2).md"},
		{"dir/report.md", "dir/report (2).md"},
		{"noext", "noext (2)"},
		{".hidden", ".hidden (2)"},
		{"archive.tar.gz", "archive.tar (2).gz"},
		{"a.verylongextension1", "a.verylongextension1 (2)"},
	}
	for _, c := range cases {
		if got := numberedName(c.name, 2); got != c.want {
			t.Errorf("numberedName(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	long := strings.Repeat("é", 200) + ".md"
	got := numberedName("dir/"+long, 12)
	file := got[len("dir/"):]
	if len(file) > nameLimit || !strings.HasSuffix(file, " (12).md") || !strings.HasPrefix(file, "é") {
		t.Fatalf("long name = %q (%d bytes)", file, len(file))
	}
	if err := checkPath(got); err != nil {
		t.Fatal(err)
	}
	if got := numberedName(strings.Repeat("x", 300), 3); len(got) != nameLimit || !strings.HasSuffix(got, "x (3)") {
		t.Fatalf("a name with no extension = %q", got)
	}
}

func TestApplyNumbersAmongTheNamesOfTheSameSave(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("theirs"), v1, bob, ""))

	res := apply(t, s, sp, putOp("a (2).md", "", "added"), putOp("a.md", v1, "mine"))

	wantOutcome(t, res, "a (2).md", OutcomeSaved)
	if f := wantOutcome(t, res, "a.md", OutcomeCopied); f.To != "a (3).md" {
		t.Fatalf("result = %+v", f)
	}
	if readText(t, s, sp, "a (2).md", "") != "added" {
		t.Fatal("a file of the same save was overwritten by a numbered copy")
	}
}

func TestApplyRefusesWhatFillsTheKnowledgeBase(t *testing.T) {
	s, _ := newStore(t, Options{MaxRepoSize: 6000})
	sp := writable(1)
	noise := make([]byte, 8000)
	rand.New(rand.NewSource(1)).Read(noise)

	res := apply(t, s, sp, Op{Kind: OpPut, Path: "noise.md", Content: bytes.NewReader(bytesOf(10, 'n'))}, Op{Kind: OpPut, Path: "noise.dat", Content: bytes.NewReader(noise)}, putOp("small.md", "", "small"))

	wantOutcome(t, res, "noise.md", OutcomeSaved)
	wantRefused(t, res, "noise.dat", apierr.CodeKnowledgeFull)
	wantOutcome(t, res, "small.md", OutcomeSaved)
}

func TestApplyNeedsWriteAccessAndAnAuthor(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	readOnly, none := sp, sp
	readOnly.Access, none.Access = access.Read, access.None

	_, err := s.Apply(ctx, readOnly, []Op{putOp("b.md", "", "x")}, cli, "")
	wantErr(t, err, ErrReadOnly)
	_, err = s.Apply(ctx, none, []Op{putOp("b.md", "", "x")}, cli, "")
	wantErr(t, err, access.ErrNotFound)
	_, err = s.Apply(ctx, readOnly, []Op{delOp("a.md", versionIn(t, s, sp, "a.md"))}, cli, "")
	wantErr(t, err, ErrReadOnly)
	_, err = s.Apply(ctx, none, []Op{delOp("a.md", versionIn(t, s, sp, "a.md"))}, cli, "")
	wantErr(t, err, access.ErrNotFound)
	_, err = s.Apply(ctx, sp, []Op{putOp("b.md", "", "x")}, Author{Name: "x"}, "")
	wantErr(t, err, ErrInvalid)
	_, err = s.Apply(ctx, sp, []Op{putOp("b.md", "", "x")}, cli, "two\nlines")
	wantErr(t, err, ErrInvalid)
	if exists(s, sp, "b.md") || !exists(s, sp, "a.md") {
		t.Fatal("a refused save changed the space")
	}
}

func TestApplyRefusesASpaceOfAnotherGeneration(t *testing.T) {
	s, dataDir := newStore(t, Options{})
	sp := writable(1)
	sp.Generation = 1
	var mu sync.Mutex
	rows := map[int64]int64{1: 1}
	s.SetSpaceCheck(func(_ context.Context, c access.Space) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		created, ok := rows[c.ID]
		return ok && (c.Generation == 0 || c.Generation == created), nil
	})
	v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	if err := s.RemoveSpace(sp); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	rows[1] = 2
	mu.Unlock()
	s.ForgetSpace(sp)

	_, err := s.Apply(ctx, sp, []Op{putOp("late.md", "", "stale")}, cli, "")
	wantErr(t, err, ErrSpaceRemoved)
	_, err = s.Apply(ctx, sp, []Op{delOp("a.md", v1)}, cli, "")
	wantErr(t, err, ErrSpaceRemoved)
	gone(t, dataDir, sp)

	fresh := sp
	fresh.Generation = 2
	apply(t, s, fresh, putOp("b.md", "", "fresh"))
	if exists(s, fresh, "late.md") {
		t.Fatal("a stale save landed in the new space")
	}
}

func TestApplyOnASpaceWithNoDocumentsOnlyAnswersForWhatIsNotThere(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)

	res := apply(t, s, sp, delOp("a.md", strings.Repeat("a", 40)), moveOp("b.md", "c.md", strings.Repeat("a", 40)))

	wantOutcome(t, res, "a.md", OutcomeUnchanged)
	wantRefused(t, res, "b.md", apierr.CodeDocDeleted)
	if res.Commit != "" || headOf(t, s, sp) != "" {
		t.Fatal("a commit in an empty space")
	}
}

func TestApplyNumbersAroundAPathAnotherChangeOfTheSameSaveDeclaredInEitherOrder(t *testing.T) {
	for _, copyFirst := range []bool{true, false} {
		s, _ := newStore(t, Options{})
		sp := writable(1)
		v1 := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
		must[Result](t)(s.Put(ctx, sp, "a.md", []byte("theirs"), v1, bob, ""))
		ops := []Op{putOp("a.md", v1, "mine"), putOp("a (2).md", "", "added")}
		if !copyFirst {
			ops[0], ops[1] = ops[1], ops[0]
		}

		res := apply(t, s, sp, ops...)

		wantOutcome(t, res, "a (2).md", OutcomeSaved)
		if f := wantOutcome(t, res, "a.md", OutcomeCopied); f.To != "a (3).md" {
			t.Fatalf("copy first %v: result = %+v", copyFirst, f)
		}
		if readText(t, s, sp, "a (2).md", "") != "added" || readText(t, s, sp, "a (3).md", "") != "mine" {
			t.Fatalf("copy first %v: a path declared by the save was taken by a numbered copy", copyFirst)
		}
	}
}

func TestApplyThatFailsAsAWholeLogsNoRemovalAndChangesNothing(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	a := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, "")).Doc.Version
	before := headOf(t, s, sp)
	var logged []string
	s.SetRemovalLog(func(_ access.Space, name string) error {
		logged = append(logged, name)
		return nil
	})
	s.SetQuota(func(access.Space, int64) (func(), error) {
		return nil, &quota.UnavailableError{Err: errors.New("down")}
	})

	_, err := s.Apply(ctx, sp, []Op{delOp("a.md", a), putOp("b.md", "", "new")}, cli, "")

	if !errors.Is(err, quota.ErrUnavailable) {
		t.Fatalf("err = %v, want the quota's unavailable error for the whole save", err)
	}
	if len(logged) != 0 || headOf(t, s, sp) != before || !exists(s, sp, "a.md") {
		t.Fatalf("a failed save left removal rows %v or changed the space", logged)
	}
}

func TestApplyExplicitMoveChecksTheTargetNameLikeAPutDoes(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	binary := []byte{0xff, 0xfe, 0x00, 'x'}
	a := must[Result](t)(s.Put(ctx, sp, "a.dat", binary, "", alice, "")).Doc.Version
	b := must[Result](t)(s.Put(ctx, sp, "b.dat", binary, "", alice, "")).Doc.Version

	res := apply(t, s, sp, moveOp("a.dat", "y.whiteboard.json", a), moveOp("b.dat", "y.md", b), putOp("ok.md", "", "ok"))

	wantRefused(t, res, "a.dat", apierr.CodeWhiteboardInvalid)
	wantRefused(t, res, "b.dat", apierr.CodeDocNotUTF8)
	wantOutcome(t, res, "ok.md", OutcomeSaved)
	if !exists(s, sp, "a.dat") || !exists(s, sp, "b.dat") || exists(s, sp, "y.whiteboard.json") || exists(s, sp, "y.md") {
		t.Fatal("a refused move changed the space")
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestApplyStopsReadingAFileAtItsKindsLimit(t *testing.T) {
	s, _ := newStore(t, Options{MaxFileSize: 8 << 20, LargeFileSize: 50})
	sp := writable(1)
	text := &countingReader{r: bytes.NewReader(bytes.Repeat([]byte("m"), 10000))}
	board := &countingReader{r: bytes.NewReader(bytes.Repeat([]byte(" "), 2*shapes.MaxFileBytes))}

	res := apply(t, s, sp,
		Op{Kind: OpPut, Path: "long.md", Content: text},
		Op{Kind: OpPut, Path: "big.whiteboard.json", Content: board},
	)

	wantRefused(t, res, "long.md", apierr.CodeFileTooLarge)
	wantRefused(t, res, "big.whiteboard.json", apierr.CodeFileTooLarge)
	if text.n > 51 || board.n > shapes.MaxFileBytes+1 {
		t.Fatalf("read %d bytes of the Markdown and %d of the whiteboard before refusing", text.n, board.n)
	}
}

func TestApplyAnOpThatFailsItsCheapChecksDoesNotClaimItsPath(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)

	res := must[ApplyResult](t)(s.Apply(ctx, sp, []Op{
		{Kind: OpPut, Path: "a.md"},
		{Kind: OpDelete, Path: "b.md"},
		putOp("a.md", "", "a"),
		putOp("b.md", "", "b"),
	}, cli, ""))

	if res.Files[0].Code != apierr.CodeBadRequest || res.Files[1].Code != apierr.CodeBadRequest {
		t.Fatalf("the refused ops = %+v, %+v", res.Files[0], res.Files[1])
	}
	for _, f := range res.Files[2:] {
		if f.Outcome != OutcomeSaved {
			t.Fatalf("%s: %q (%q) after a refused op on the same path", f.Path, f.Outcome, f.Code)
		}
	}
}
