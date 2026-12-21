package backup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

var author = knowledge.Author{Name: "Alice", Email: "alice@example.com"}

type busySpace struct {
	sp       access.Space
	store    *knowledge.Store
	versions map[string]string
}

func (b *busySpace) put(name string, content []byte) {
	r, err := b.store.Put(context.Background(), b.sp, name, content, b.versions[name], author, "")
	if err == nil {
		b.versions[name] = r.Doc.Version
	}
}

func (b *busySpace) removeOld(name string) {
	_, _ = b.store.RemoveOldVersions(context.Background(), b.sp, name, b.versions[name], author)
}

func newBusySpaces(t *testing.T, dir string, n int) []*busySpace {
	t.Helper()
	store := knowledge.New(dir, knowledge.Options{})
	spaces := make([]*busySpace, n)
	for i := range spaces {
		b := &busySpace{
			sp:       access.Space{ID: int64(i + 1), WorkspaceID: 1, Kind: access.Shared, Access: access.Write},
			store:    store,
			versions: map[string]string{},
		}
		b.put("notes.md", []byte("first notes"))
		b.put("song.mp3", []byte("first take"))
		spaces[i] = b
	}
	return spaces
}

func (b *busySpace) churn(stop *atomic.Bool) {
	for i := 0; !stop.Load(); i++ {
		b.put("notes.md", fmt.Appendf(nil, "notes %d", i))
		b.put("song.mp3", fmt.Appendf(nil, "take %d of %d", i, b.sp.ID))
		b.put("memo-"+strconv.Itoa(i%3)+".mp3", bytes.Repeat([]byte{byte(i)}, 1+i%7))
		if i%9 == 8 {
			b.removeOld("notes.md")
		}
	}
}

func restoreAndCheck(t *testing.T, archive []byte, spaces []*busySpace) {
	t.Helper()
	ctx := context.Background()
	restored := t.TempDir()
	if _, err := Restore(ctx, bytes.NewReader(archive), restored); err != nil {
		t.Fatal(err)
	}
	for _, b := range spaces {
		blobs, err := knowledge.CheckBlobs(ctx, restored, b.sp.WorkspaceID, b.sp.ID)
		if err != nil || !blobs.Present || blobs.Bad != 0 || blobs.HeadBroken {
			t.Fatalf("space %d repositories = %+v, %v", b.sp.ID, blobs, err)
		}
		large, err := knowledge.CheckLargeObjects(ctx, restored, b.sp.WorkspaceID, b.sp.ID)
		if err != nil || !large.Present || large.Bad != 0 {
			t.Fatalf("space %d large objects = %+v, %v", b.sp.ID, large, err)
		}
	}
}

func backupBytes(dir string) ([]byte, error) {
	var buf bytes.Buffer
	_, err := Create(context.Background(), dir, "test", &buf, Options{Uncompressed: true})
	return buf.Bytes(), err
}

func backupNow(t *testing.T, dir string) []byte {
	t.Helper()
	archive, err := backupBytes(dir)
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestLiveBackupsOfBusySpacesRestoreAndVerify(t *testing.T) {
	rounds := 30
	if testing.Short() {
		rounds = 8
	}
	var attempts, firsts atomic.Int64
	for round := range rounds {
		dir := t.TempDir()
		spaces := newBusySpaces(t, dir, 3)
		var stop atomic.Bool
		var wg sync.WaitGroup
		for _, b := range spaces {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b.churn(&stop)
			}()
		}
		seen := map[string]bool{}
		afterRefs = func(spaceDir string) {
			attempts.Add(1)
			if !seen[spaceDir] {
				seen[spaceDir] = true
				firsts.Add(1)
				time.Sleep(25 * time.Millisecond)
			}
		}
		var buf bytes.Buffer
		res, err := Create(context.Background(), dir, "test", &buf, Options{Uncompressed: true})
		afterRefs = nil
		stop.Store(true)
		wg.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Damaged) != 0 {
			t.Fatalf("round %d: busy but sound repositories were reported damaged: %v", round, res.Damaged)
		}
		archive := buf.Bytes()
		t.Run(fmt.Sprintf("round %d", round), func(t *testing.T) { restoreAndCheck(t, archive, spaces) })
	}
	if attempts.Load() <= firsts.Load() {
		t.Fatalf("no space was staged again in %d rounds (%d attempts for %d first ones)", rounds, attempts.Load(), firsts.Load())
	}
}

func TestBackupRetriesASpaceWhoseFileIsReplacedAfterItsRefsWereCopied(t *testing.T) {
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 2)
	var hooks atomic.Int64
	afterRefs = func(spaceDir string) {
		if hooks.Add(1) > int64(len(spaces)) {
			return
		}
		for _, b := range spaces {
			if b.sp.Dir(dir) == spaceDir {
				b.put("song.mp3", []byte("a replacement that collects the old bytes"))
			}
		}
	}
	t.Cleanup(func() { afterRefs = nil })
	archive := backupNow(t, dir)
	if got := hooks.Load(); got <= int64(len(spaces)) {
		t.Fatalf("copied the spaces in %d attempts, want a retry after the replacement", got)
	}
	restoreAndCheck(t, archive, spaces)
}

func TestBackupRetriesASpaceWhoseHistoryIsRewrittenDuringTheCopy(t *testing.T) {
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 2)
	for _, b := range spaces {
		b.put("song.mp3", []byte("second take"))
		b.put("notes.md", []byte("second notes"))
	}
	var hooks atomic.Int64
	afterRefs = func(spaceDir string) {
		if hooks.Add(1) > int64(len(spaces)) {
			return
		}
		for _, b := range spaces {
			if b.sp.Dir(dir) == spaceDir {
				b.removeOld("notes.md")
			}
		}
	}
	t.Cleanup(func() { afterRefs = nil })
	archive := backupNow(t, dir)
	if got := hooks.Load(); got <= int64(len(spaces)) {
		t.Fatalf("copied the spaces in %d attempts, want a retry after the rewrite", got)
	}
	restoreAndCheck(t, archive, spaces)
}

func TestBackupLeavesNoStagedCopyBehind(t *testing.T) {
	dir := t.TempDir()
	newBusySpaces(t, dir, 1)
	backupNow(t, dir)
	left, err := filepath.Glob(filepath.Join(dir, tmpPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, "workspaces", "1", "spaces", "1", ".git", "lfs", "objects")); err != nil {
		t.Fatal(err)
	}
}
