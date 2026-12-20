package knowledge

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

type holdSwitch struct {
	on         atomic.Bool
	generation atomic.Int64
	fail       atomic.Bool
}

func (h *holdSwitch) check(sp access.Space) (bool, error) {
	if h.fail.Load() {
		return false, errors.New("the holds can't be read")
	}
	return h.on.Load() && sp.Generation == h.generation.Load(), nil
}

func heldStore(t *testing.T, opts Options) (*Store, string, *holdSwitch) {
	t.Helper()
	s, dataDir := newStore(t, opts)
	h := &holdSwitch{}
	h.generation.Store(7)
	s.SetLegalHold(h.check)
	return s, dataDir, h
}

func heldSpace(id int64) access.Space {
	sp := writable(id)
	sp.Generation = 7
	return sp
}

func wantHold(t *testing.T, err error) {
	t.Helper()
	wantErr(t, err, ErrConflict)
	refusal, ok := classify(err)
	if !ok || refusal.Code != apierr.CodeLegalHoldInForce {
		t.Fatalf("err = %v, want code %s", err, apierr.CodeLegalHoldInForce)
	}
}

func TestLegalHoldRefusesRemovingOldVersions(t *testing.T) {
	tick(t)
	s, dataDir, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	old := []byte("# Notes\n\nthe first text\n")
	r := must[Result](t)(s.Put(ctx, sp, "notes.md", old, "", alice, ""))
	r = must[Result](t)(s.Put(ctx, sp, "notes.md", []byte("# Notes\n\nthe second text\n"), r.Doc.Version, alice, ""))
	before := gitHistory(t, dataDir, sp)

	hold.on.Store(true)
	_, err := s.RemoveOldVersions(ctx, sp, "notes.md", r.Doc.Version, bob)
	wantHold(t, err)
	if after := gitHistory(t, dataDir, sp); len(after) != len(before) || after[0].id != before[0].id || !hasGitObject(t, dataDir, sp, blobHash(old)) {
		t.Fatal("a refused removal changed the history")
	}

	hold.on.Store(false)
	res := must[Removed](t)(s.RemoveOldVersions(ctx, sp, "notes.md", r.Doc.Version, bob))
	if res.Removed != 1 || hasGitObject(t, dataDir, sp, blobHash(old)) {
		t.Fatalf("a released hold still refused: %+v", res)
	}
}

func TestLegalHoldOfAnOlderGenerationDoesNotTouchANewSpace(t *testing.T) {
	tick(t)
	s, _, hold := heldStore(t, Options{})
	hold.on.Store(true)
	fresh := heldSpace(1)
	fresh.Generation = 8
	old := []byte("# Notes\n\nthe first text\n")
	r := must[Result](t)(s.Put(ctx, fresh, "notes.md", old, "", alice, ""))
	r = must[Result](t)(s.Put(ctx, fresh, "notes.md", []byte("# Notes\n\nthe second text\n"), r.Doc.Version, alice, ""))
	res := must[Removed](t)(s.RemoveOldVersions(ctx, fresh, "notes.md", r.Doc.Version, bob))
	if res.Removed != 1 {
		t.Fatalf("a hold on an earlier space with this id refused: %+v", res)
	}
}

func TestLegalHoldRefusesDeletingAnUnversionedFileAndKeepsItsBytes(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	song := []byte("the song's bytes")
	r := must[Result](t)(s.Put(ctx, sp, "song.mp3", song, "", alice, ""))
	before := gitHistory(t, dataDir, sp)

	hold.on.Store(true)
	_, err := s.Delete(ctx, sp, "song.mp3", r.Doc.Version, bob, "")
	wantHold(t, err)
	_, err = s.DeleteKept(ctx, sp, "song.mp3", r.Doc.Version, bob, "")
	wantHold(t, err)
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs(song)) {
		t.Fatalf("objects = %v after a refused delete", got)
	}
	if after := gitHistory(t, dataDir, sp); len(after) != len(before) {
		t.Fatal("a refused delete made a commit")
	}
	if got, err := openBytes(t, s, sp, "song.mp3", ""); err != nil || string(got) != string(song) {
		t.Fatalf("the file = %q, %v", got, err)
	}

	hold.on.Store(false)
	must[Result](t)(s.Delete(ctx, sp, "song.mp3", r.Doc.Version, bob, ""))
	if got := objectsOnDisk(t, dataDir, sp); len(got) != 0 {
		t.Fatalf("objects = %v after the released hold's delete", got)
	}
}

func TestLegalHoldAllowsOrdinaryVersionedEditsAndDeletes(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{})
	hold.on.Store(true)
	sp := heldSpace(1)
	r := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	r = must[Result](t)(s.Put(ctx, sp, "a.md", []byte("two"), r.Doc.Version, alice, ""))
	moved := must[Result](t)(s.Move(ctx, sp, "a.md", "b.md", r.Doc.Version, alice, ""))
	must[Result](t)(s.Delete(ctx, sp, "b.md", moved.Doc.Version, alice, ""))
	if !hasGitObject(t, dataDir, sp, blobHash([]byte("one"))) {
		t.Fatal("history lost a version")
	}
}

func TestLegalHoldKeepsTheOldBytesOfAnOverwrittenUnversionedFile(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	first, second := []byte("first take"), []byte("second take")
	r := must[Result](t)(s.Put(ctx, sp, "song.mp3", first, "", alice, ""))

	hold.on.Store(true)
	must[Result](t)(s.Put(ctx, sp, "song.mp3", second, r.Doc.Version, alice, ""))
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs(first, second); !slices.Equal(got, want) {
		t.Fatalf("objects in a held space = %v, want %v", got, want)
	}

	hold.on.Store(false)
	memo := []byte("a voice memo")
	must[Result](t)(s.Put(ctx, sp, "memo.mp3", memo, "", alice, ""))
	if got, want := objectsOnDisk(t, dataDir, sp), sortedOIDs(second, memo); !slices.Equal(got, want) {
		t.Fatalf("objects after the release = %v, want %v", got, want)
	}
}

func TestLegalHoldRefusesAVersionedFileBecomingUnversioned(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{LargeFileSize: 100})
	sp := heldSpace(1)
	small := []byte("small, kept in git")
	r := must[Result](t)(s.Put(ctx, sp, "f.bin", small, "", alice, ""))
	before := gitHistory(t, dataDir, sp)

	hold.on.Store(true)
	_, err := s.Put(ctx, sp, "f.bin", bytesOf(200, 'x'), r.Doc.Version, alice, "")
	wantHold(t, err)
	_, err = s.Move(ctx, sp, "f.bin", "f.mp3", r.Doc.Version, alice, "")
	wantHold(t, err)
	after := gitHistory(t, dataDir, sp)
	if len(after) != len(before) || after[0].id != before[0].id || !hasGitObject(t, dataDir, sp, blobHash(small)) {
		t.Fatal("a refused change rewrote history")
	}
	checkClean(t, dataDir, sp, map[string]string{"f.bin": string(small)})

	hold.on.Store(false)
	must[Result](t)(s.Put(ctx, sp, "f.bin", bytesOf(200, 'x'), r.Doc.Version, alice, ""))
	if hasGitObject(t, dataDir, sp, blobHash(small)) {
		t.Fatal("the released hold still kept the old version")
	}
}

func TestLegalHoldRefusesFolderDeletionWithUnversionedFiles(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	s.SetRemovalBatch(func(access.Space, []string) error { return nil })
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("alpha"), "", alice, ""))
	audio := []byte("audio")
	must[Result](t)(s.Put(ctx, sp, "folder/audio.mp3", audio, "", alice, ""))
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	before := gitHistory(t, dataDir, sp)

	hold.on.Store(true)
	_, err := s.DeleteFolder(ctx, sp, "folder", preview.Version, alice)
	wantHold(t, err)
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs(audio)) {
		t.Fatalf("objects = %v", got)
	}
	if after := gitHistory(t, dataDir, sp); len(after) != len(before) {
		t.Fatal("a refused folder deletion made a commit")
	}

}

func TestLegalHoldAllowsDeletingAFolderOfVersionedFiles(t *testing.T) {
	s, _, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	s.SetRemovalBatch(func(access.Space, []string) error { return nil })
	must[Result](t)(s.Put(ctx, sp, "folder/a.md", []byte("alpha"), "", alice, ""))
	hold.on.Store(true)
	preview := must[FolderDeletionPreview](t)(s.PreviewFolderDeletion(ctx, sp, "folder"))
	must[Result](t)(s.DeleteFolder(ctx, sp, "folder", preview.Version, alice))
}

func TestLegalHoldRefusesWhenTheHoldsCannotBeRead(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	song := []byte("the song's bytes")
	r := must[Result](t)(s.Put(ctx, sp, "song.mp3", song, "", alice, ""))

	hold.fail.Store(true)
	if _, err := s.Delete(ctx, sp, "song.mp3", r.Doc.Version, bob, ""); err == nil {
		t.Fatal("a delete went through while the holds couldn't be read")
	}
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs(song)) {
		t.Fatalf("objects = %v", got)
	}
	hold.fail.Store(false)
	must[Result](t)(s.Delete(ctx, sp, "song.mp3", r.Doc.Version, bob, ""))
}

func TestLegalHoldLetsAJournaledRewriteFinish(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{LargeFileSize: 100})
	sp := heldSpace(1)
	r := must[Result](t)(s.Put(ctx, sp, "f.bin", []byte("small"), "", alice, ""))
	rewriteFault = func(string) error { return errors.New("crash") }
	t.Cleanup(func() { rewriteFault = nil })
	must[Result](t)(s.Put(ctx, sp, "f.bin", bytesOf(200, 'x'), r.Doc.Version, alice, ""))
	rewriteFault = nil

	hold.on.Store(true)
	must[Result](t)(s.Put(ctx, sp, "other.md", []byte("next"), "", alice, ""))
	if hasGitObject(t, dataDir, sp, blobHash([]byte("small"))) {
		t.Fatal("a hold placed after the journal stopped it from finishing")
	}
}

func TestLegalHoldDoesNotStopTheAccountPurgesAnonymization(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{})
	sp := heldSpace(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	hold.on.Store(true)
	n, err := s.AnonymizeAuthors(ctx, sp, []string{alice.Email})
	if err != nil || n != 1 {
		t.Fatalf("anonymized %d, %v", n, err)
	}
	if after := gitHistory(t, dataDir, sp); len(after) == 0 {
		t.Fatal("no history")
	}
}

func TestLegalHoldRefusesApplyingAnUnversionedDeleteOrConversion(t *testing.T) {
	s, dataDir, hold := heldStore(t, Options{LargeFileSize: 100})
	sp := heldSpace(1)
	song := []byte("the song's bytes")
	must[Result](t)(s.Put(ctx, sp, "song.mp3", song, "", alice, ""))
	must[Result](t)(s.Put(ctx, sp, "f.bin", []byte("small"), "", alice, ""))
	songVersion, binVersion := versionIn(t, s, sp, "song.mp3"), versionIn(t, s, sp, "f.bin")
	head := headOf(t, s, sp)

	hold.on.Store(true)
	res := apply(t, s, sp, delOp("song.mp3", songVersion), putOp("f.bin", binVersion, string(bytesOf(200, 'x'))))
	wantRefused(t, res, "song.mp3", apierr.CodeLegalHoldInForce)
	wantRefused(t, res, "f.bin", apierr.CodeLegalHoldInForce)
	if got := headOf(t, s, sp); got != head {
		t.Fatal("a refused save made a commit")
	}
	if got := objectsOnDisk(t, dataDir, sp); !slices.Equal(got, sortedOIDs(song)) {
		t.Fatalf("objects = %v", got)
	}
	if !hasGitObject(t, dataDir, sp, blobHash([]byte("small"))) {
		t.Fatal("history lost a version")
	}

	hold.on.Store(false)
	res = apply(t, s, sp, delOp("song.mp3", songVersion))
	wantOutcome(t, res, "song.mp3", OutcomeDeleted)
}
