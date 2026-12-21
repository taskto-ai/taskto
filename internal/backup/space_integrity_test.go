package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"

	"taskto.ai/taskto/internal/knowledge"
)

func spaceName(b *busySpace) string {
	return "workspaces/1/spaces/" + strconv.FormatInt(b.sp.ID, 10) + "/.git"
}

func archiveNames(t *testing.T, archive []byte) []string {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(archive))
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

func resetSeams(t *testing.T) {
	t.Helper()
	window, damagedWait := repositoryWindow, damagedPause
	t.Cleanup(func() {
		afterRefs, beforeLink, beforeAdd, beforePackedRefs, duringDamagedCheck = nil, nil, nil, nil, nil
		linkFile, availableBytes = os.Link, diskAvailable
		repositoryWindow, damagedPause = window, damagedWait
	})
}

func plantPack(t *testing.T, b *busySpace, dir string) string {
	t.Helper()
	pack := filepath.Join(b.sp.Dir(dir), ".git", "objects", "pack", "pack-0123.pack")
	if err := os.MkdirAll(filepath.Dir(pack), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pack, []byte("a pack"), 0o600); err != nil {
		t.Fatal(err)
	}
	return pack
}

func TestPinRefusesAPackThatWasListedAndThenRemoved(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	pack := plantPack(t, b, dir)
	beforeLink = func(src string) error {
		if src == pack {
			return os.Remove(pack)
		}
		return nil
	}
	p := &pinner{ctx: context.Background(), tmp: t.TempDir()}
	err := p.pin(filepath.Join(b.sp.Dir(dir), ".git"), filepath.Join(t.TempDir(), ".git"))
	if !errors.Is(err, knowledge.ErrCopyUnsafe) {
		t.Fatalf("pin = %v, want ErrCopyUnsafe", err)
	}
}

func TestPinRefusesAPackRemovedBeforeItIsCopiedWhereLinksAreNotPossible(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	pack := plantPack(t, b, dir)
	beforeLink = func(src string) error {
		if src == pack {
			return os.Remove(pack)
		}
		return nil
	}
	linkFile = func(string, string) error { return syscall.EXDEV }
	p := &pinner{ctx: context.Background(), tmp: t.TempDir()}
	err := p.pin(filepath.Join(b.sp.Dir(dir), ".git"), filepath.Join(t.TempDir(), ".git"))
	if !errors.Is(err, knowledge.ErrCopyUnsafe) {
		t.Fatalf("pin = %v, want ErrCopyUnsafe", err)
	}
}

func TestBackupStagesAgainWhenAPackIsRemovedBeforeItIsCopiedWhereLinksAreNotPossible(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 1)
	pack := plantPack(t, spaces[0], dir)
	var attempts atomic.Int64
	afterRefs = func(string) { attempts.Add(1) }
	beforeLink = func(src string) error {
		if src == pack {
			return os.Remove(pack)
		}
		return nil
	}
	linkFile = func(string, string) error { return syscall.EXDEV }
	restoreAndCheck(t, backupNow(t, dir), spaces)
	if attempts.Load() != 2 {
		t.Fatalf("staged %d times, want 2", attempts.Load())
	}
}

func TestBackupStagesAgainWhenAPackIsRemovedAfterItWasListed(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 1)
	pack := plantPack(t, spaces[0], dir)
	var attempts atomic.Int64
	afterRefs = func(string) { attempts.Add(1) }
	beforeLink = func(src string) error {
		if src == pack {
			return os.Remove(pack)
		}
		return nil
	}
	restoreAndCheck(t, backupNow(t, dir), spaces)
	if attempts.Load() != 2 {
		t.Fatalf("staged %d times, want 2", attempts.Load())
	}
}

func TestBackupStopsStagingAgainOnceTheWindowIsOver(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	pack := filepath.Join(b.sp.Dir(dir), ".git", "objects", "pack", "pack-0123.pack")
	var attempts atomic.Int64
	afterRefs = func(string) {
		attempts.Add(1)
		_ = os.MkdirAll(filepath.Dir(pack), 0o700)
		_ = os.WriteFile(pack, []byte("a pack"), 0o600)
	}
	beforeLink = func(src string) error {
		if src == pack {
			return os.Remove(pack)
		}
		return nil
	}
	repositoryWindow = 50 * time.Millisecond
	_, err := backupBytes(dir)
	if err == nil || !strings.Contains(err.Error(), "kept changing") {
		t.Fatalf("err = %v, want the repository kept changing", err)
	}
	if got := attempts.Load(); got < 2 || got >= repositoryAttempts {
		t.Fatalf("staged %d times, want it cut short by the window", got)
	}
}

func TestBackupStopsWaitingBetweenAttemptsWhenCancelled(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	pack := filepath.Join(b.sp.Dir(dir), ".git", "objects", "pack", "pack-0123.pack")
	ctx, cancel := context.WithCancel(context.Background())
	afterRefs = func(string) {
		_ = os.MkdirAll(filepath.Dir(pack), 0o700)
		_ = os.WriteFile(pack, []byte("a pack"), 0o600)
	}
	beforeLink = func(src string) error {
		if src == pack {
			cancel()
			return os.Remove(pack)
		}
		return nil
	}
	started := time.Now()
	_, err := Create(ctx, dir, "test", io.Discard, Options{Uncompressed: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("took %s to notice the cancellation", time.Since(started))
	}
}

func TestBackupFailsWithTheInputOutputErrorAndDoesNotStageAgain(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	newBusySpaces(t, dir, 1)
	var calls atomic.Int64
	beforeLink = func(src string) error {
		calls.Add(1)
		return &fs.PathError{Op: "read", Path: src, Err: syscall.EIO}
	}
	_, err := backupBytes(dir)
	if !errors.Is(err, syscall.EIO) || errors.Is(err, knowledge.ErrCopyUnsafe) || strings.Contains(err.Error(), "kept changing") {
		t.Fatalf("err = %v, want the input/output error as it is", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("staged %d times, want 1", calls.Load())
	}
}

func TestAFailingPinLeavesNoStagedCopyBehind(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	beforeLink = func(src string) error { return &fs.PathError{Op: "read", Path: src, Err: syscall.EIO} }
	live := filepath.Join(b.sp.Dir(dir), ".git")
	info, err := os.Lstat(live)
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	_, err = copyRepository(context.Background(), tar.NewWriter(io.Discard), tmp, dir, "workspaces/1/spaces/1/.git", fs.FileInfoToDirEntry(info))
	if err == nil {
		t.Fatal("copyRepository succeeded")
	}
	left, err := os.ReadDir(tmp)
	if err != nil || len(left) != 0 {
		t.Fatalf("left behind: %v, %v", left, err)
	}
}

func TestBackupSkipsASpaceRemovedWhileItRuns(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 2)
	gone := spaces[0]
	afterRefs = func(spaceDir string) {
		if spaceDir == gone.sp.Dir(dir) {
			_ = os.RemoveAll(spaceDir)
		}
	}
	var buf bytes.Buffer
	res, err := Create(context.Background(), dir, "test", &buf, Options{Uncompressed: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Vanished, []string{spaceName(gone)}) || len(res.Damaged) != 0 {
		t.Fatalf("vanished = %v, damaged = %v", res.Vanished, res.Damaged)
	}
	for _, n := range archiveNames(t, buf.Bytes()) {
		if strings.HasPrefix(n, spaceName(gone)+"/") {
			t.Fatalf("the archive holds %s of a removed space", n)
		}
	}
	restoreAndCheck(t, buf.Bytes(), spaces[1:])
}

func TestBackupRecordsADamagedRepositoryAndBacksItUpAsItIs(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 2)
	for _, b := range spaces {
		b.put("notes.md", []byte("second notes"))
		b.put("notes.md", []byte("third notes"))
	}
	damaged := spaces[0]
	repo, err := git.PlainOpen(damaged.sp.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	parent := commit.ParentHashes[0]
	if err := os.Remove(filepath.Join(damaged.sp.Dir(dir), ".git", "objects", parent.String()[:2], parent.String()[2:])); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	res, err := Create(context.Background(), dir, "test", &buf, Options{Uncompressed: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Damaged, []string{spaceName(damaged)}) {
		t.Fatalf("damaged = %v, want %s", res.Damaged, spaceName(damaged))
	}
	restored := t.TempDir()
	if _, err := Restore(context.Background(), &buf, restored); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(restored, "workspaces", "1", "spaces", "1", ".git", "objects", head.Hash().String()[:2], head.Hash().String()[2:])); err != nil {
		t.Fatalf("the damaged repository's head isn't in the archive: %v", err)
	}
}

func TestARepositoryThatChangesWhileItIsCheckedIsNotDamaged(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	b.put("notes.md", []byte("second notes"))
	live := filepath.Join(b.sp.Dir(dir), ".git")
	repo, err := git.PlainOpen(b.sp.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	parent := commit.ParentHashes[0]
	if err := os.Remove(filepath.Join(live, "objects", parent.String()[:2], parent.String()[2:])); err != nil {
		t.Fatal(err)
	}
	damagedPause = time.Millisecond
	if got, err := isDamaged(context.Background(), live); err != nil || !got {
		t.Fatalf("isDamaged = %v, %v, want true while nothing changes", got, err)
	}
	duringDamagedCheck = func(string) { b.put("notes.md", []byte("written during the check")) }
	if got, err := isDamaged(context.Background(), live); err != nil || got {
		t.Fatalf("isDamaged = %v, %v, want false when a reference moves during the check", got, err)
	}
}

func TestARepositoryThatFailsTheCheckOnlyOnceIsNotDamaged(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	b.put("notes.md", []byte("second notes"))
	live := filepath.Join(b.sp.Dir(dir), ".git")
	repo, err := git.PlainOpen(b.sp.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil {
		t.Fatal(err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatal(err)
	}
	parent := commit.ParentHashes[0]
	object := filepath.Join(live, "objects", parent.String()[:2], parent.String()[2:])
	content, err := os.ReadFile(object)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(object); err != nil {
		t.Fatal(err)
	}
	damagedPause = time.Millisecond
	var checks int
	duringDamagedCheck = func(string) {
		checks++
		if checks == 2 {
			if err := os.WriteFile(object, content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, err := isDamaged(context.Background(), live); err != nil || got {
		t.Fatalf("isDamaged = %v, %v, want false when the second check passes", got, err)
	}
	if checks != 2 {
		t.Fatalf("checked %d times, want 2", checks)
	}
}

func TestVanishedFilesFailTheBackupExceptTemporaryOnesInASpace(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	newBusySpaces(t, dir, 1)
	files := map[string]bool{
		"server.key":                                false,
		"stray.tmp":                                 false,
		"workspaces/1/spaces/1/notes.md.lock":       true,
		"workspaces/1/spaces/1/.git/description":    false,
		"workspaces/1/spaces/1/notes-copy.md":       false,
		"workspaces/1/spaces/1/.git/config.lock":    true,
		"workspaces/1/spaces/1/.git/taskto-pending": true,
		"workspaces/1/spaces/1/taskto-pending":      false,
		"workspaces/1/spaces/1/.taskto-1234.tmp":    true,
		"workspaces/1/spaces/1/.git/tmp_obj_1":      true,
	}
	for name := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tolerated := range files {
		t.Run(name, func(t *testing.T) {
			beforeAdd = func(n string) {
				if n == name {
					_ = os.Remove(filepath.Join(dir, filepath.FromSlash(name)))
				}
			}
			_, err := backupBytes(dir)
			if tolerated && err != nil {
				t.Fatalf("a removed %s failed the backup: %v", name, err)
			}
			if !tolerated && !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("err = %v, want the backup to fail with the missing file", err)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBackupLeavesTheUploadsInProgressOutOfTheArchive(t *testing.T) {
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	upload := filepath.Join(b.sp.Dir(dir), ".git", "lfs", "tmp", "upload-1")
	if err := os.MkdirAll(filepath.Dir(upload), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(upload, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range archiveNames(t, backupNow(t, dir)) {
		if strings.Contains(n, "lfs/tmp") {
			t.Fatalf("the archive holds %s", n)
		}
	}
}

func TestBackupCopiesWhereHardLinksAreNotPossible(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 1)
	linkFile = func(string, string) error { return errors.ErrUnsupported }
	var buf bytes.Buffer
	res, err := Create(context.Background(), dir, "test", &buf, Options{Uncompressed: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Staging.Linked != 0 || res.Staging.Copied == 0 || res.Staging.CopiedBytes == 0 {
		t.Fatalf("staging = %+v, want only copies", res.Staging)
	}
	restoreAndCheck(t, buf.Bytes(), spaces)
}

func TestBackupLinksWhenItCan(t *testing.T) {
	dir := t.TempDir()
	newBusySpaces(t, dir, 1)
	var buf bytes.Buffer
	res, err := Create(context.Background(), dir, "test", &buf, Options{Uncompressed: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Staging.Linked == 0 || res.Staging.Copied != 0 {
		t.Fatalf("staging = %+v, want only links", res.Staging)
	}
}

func TestBackupRefusesToCopyWithoutRoomForTheCopy(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	newBusySpaces(t, dir, 1)
	linkFile = func(string, string) error { return errors.ErrUnsupported }
	availableBytes = func(context.Context, string) (int64, bool) { return 1, true }
	_, err := backupBytes(dir)
	if err == nil || !strings.Contains(err.Error(), "not enough free space") || errors.Is(err, knowledge.ErrCopyUnsafe) {
		t.Fatalf("err = %v, want a refusal for lack of space", err)
	}
}

func TestBackupCopiesWhenTheFreeSpaceIsUnknown(t *testing.T) {
	resetSeams(t)
	dir := t.TempDir()
	spaces := newBusySpaces(t, dir, 1)
	linkFile = func(string, string) error { return errors.ErrUnsupported }
	availableBytes = func(context.Context, string) (int64, bool) { return 0, false }
	restoreAndCheck(t, backupNow(t, dir), spaces)
}

func TestBackupReadsAHugeSmallFileOfARepositoryWithoutHoldingItWhole(t *testing.T) {
	dir := t.TempDir()
	b := newBusySpaces(t, dir, 1)[0]
	big := bytes.Repeat([]byte("d"), 2*maxSmallFile)
	if err := os.WriteFile(filepath.Join(b.sp.Dir(dir), ".git", "description"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	restored := t.TempDir()
	if _, err := Restore(context.Background(), bytes.NewReader(backupNow(t, dir)), restored); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(restored, "workspaces", "1", "spaces", "1", ".git", "description"))
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("description = %d bytes, %v", len(got), err)
	}
}

func TestReadCappedRefusesAFileOverTheCap(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("12345678901"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCapped(p, 10); err == nil {
		t.Fatal("read a file over the cap")
	}
	if b, err := readCapped(p, 11); err != nil || len(b) != 11 {
		t.Fatalf("readCapped = %q, %v", b, err)
	}
}

const refHash = "0123456789abcdef0123456789abcdef01234567\n"

func newRefsRepository(t *testing.T) string {
	t.Helper()
	live := filepath.Join(t.TempDir(), ".git")
	for name, content := range map[string]string{"HEAD": "ref: refs/heads/main\n", "refs/heads/main": refHash} {
		p := filepath.Join(live, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return live
}

func TestReadRefsKeepsAReferencePackedWhileItReads(t *testing.T) {
	resetSeams(t)
	live := newRefsRepository(t)
	beforePackedRefs = func() {
		packed := "# pack-refs\n" + strings.TrimSpace(refHash) + " refs/heads/main\n"
		_ = os.WriteFile(filepath.Join(live, "packed-refs"), []byte(packed), 0o600)
		_ = os.Remove(filepath.Join(live, "refs", "heads", "main"))
	}
	refs, err := readRefs(context.Background(), live)
	if err != nil {
		t.Fatal(err)
	}
	_, loose := refs[filepath.Join("refs", "heads", "main")]
	_, packed := refs["packed-refs"]
	if !loose || !packed {
		t.Fatalf("refs = %v, want the loose reference read first and the packed ones after", refs)
	}
}

func TestReadRefsReadsPackedRefsLast(t *testing.T) {
	resetSeams(t)
	live := newRefsRepository(t)
	if err := os.WriteFile(filepath.Join(live, "packed-refs"), []byte("# pack-refs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var packedWhenHooked bool
	beforePackedRefs = func() {
		p := filepath.Join(live, "refs", "heads", "main")
		_ = os.WriteFile(p, []byte(strings.Replace(refHash, "0", "1", 1)), 0o600)
		packedWhenHooked = true
	}
	refs, err := readRefs(context.Background(), live)
	if err != nil || !packedWhenHooked {
		t.Fatalf("readRefs = %v, %v", refs, err)
	}
	if got := string(refs[filepath.Join("refs", "heads", "main")]); got != refHash {
		t.Fatalf("main = %q, want the value read before packed-refs", got)
	}
}

func TestReadRefsSkipsTemporaryAndLockFiles(t *testing.T) {
	live := newRefsRepository(t)
	for _, n := range []string{"main.lock", "main.tmp"} {
		if err := os.WriteFile(filepath.Join(live, "refs", "heads", n), []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	refs, err := readRefs(context.Background(), live)
	if err != nil {
		t.Fatal(err)
	}
	for name := range refs {
		if strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".tmp") {
			t.Fatalf("read %s", name)
		}
	}
}

func TestReadRefsStopsWaitingForAHalfWrittenReferenceWhenCancelled(t *testing.T) {
	live := newRefsRepository(t)
	if err := os.WriteFile(filepath.Join(live, "refs", "heads", "main"), []byte("0123"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := readRefs(ctx, live); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 80*time.Millisecond {
		t.Fatalf("readRefs = %v after %s, want the deadline to end the wait", err, time.Since(started))
	}
	if _, err := readRefs(context.Background(), live); !errors.Is(err, knowledge.ErrCopyUnsafe) {
		t.Fatalf("err = %v, want ErrCopyUnsafe for a reference that stays half written", err)
	}
}
