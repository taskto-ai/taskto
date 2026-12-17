package nodefolders_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodefolders"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
}

func TestWindowsFolderListsReadsAndWrites(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "notes/today.txt", "hello")
	ctx := context.Background()
	list, err := r.client.List(ctx, readWriteID, "notes")
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "today.txt" {
		t.Fatalf("list %v, %v", list, err)
	}
	part, err := r.client.Read(ctx, readWriteID, "notes/today.txt", 1, 3)
	if err != nil || string(part.Data) != "ell" {
		t.Fatalf("read %q, %v", part.Data, err)
	}
	if _, err := upload(r, readWriteID, "out/new.txt", []byte("written"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := upload(r, readWriteID, "out/new.txt", []byte("other"), false); !errors.Is(err, nodefolders.ErrExists) {
		t.Fatalf("a write over a file: %v", err)
	}
	if _, err := upload(r, readWriteID, "out/new.txt", []byte("replaced"), true); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(r.shared, "out", "new.txt")); err != nil || string(got) != "replaced" {
		t.Fatalf("the file holds %q, %v", got, err)
	}
	entries := stagedEntries(r)
	if len(entries) != 2 {
		t.Fatalf("the upload area holds %v", entries)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".done") {
			t.Fatalf("the upload area holds %v", entries)
		}
	}
}

func TestWindowsInterruptedUploadResumes(t *testing.T) {
	r := newRig(t)
	data := make([]byte, 17<<20+123)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var starts, puts int
	client := nodefolders.NewClient(&http.Client{Transport: direct{h: r.h, identity: identity, fail: func(req *http.Request) error {
		mu.Lock()
		defer mu.Unlock()
		if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/uploads") {
			starts++
		}
		if req.Method == http.MethodPut {
			if puts++; puts == 2 {
				return errors.New("the tunnel dropped")
			}
		}
		return nil
	}}}, user)
	if _, err := client.Upload(context.Background(), readWriteID, "big/file.bin", false, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(r.shared, "big", "file.bin"))
	if err != nil || !bytes.Equal(written, data) {
		t.Fatalf("the file differs: %v", err)
	}
	if starts != 2 {
		t.Fatalf("the upload started %d times", starts)
	}
}

func TestWindowsReadOnlyFolderTakesNoWrite(t *testing.T) {
	r := newRig(t)
	readonly := filepath.Join(r.base, "readonly")
	r.write(readonly, "a.txt", "a")
	if _, err := upload(r, readOnlyID, "b.txt", []byte("b"), true); !errors.Is(err, nodefolders.ErrReadOnly) {
		t.Fatalf("write: %v", err)
	}
	if _, err := upload(r, readOnlyID, "a.txt", []byte("changed"), true); !errors.Is(err, nodefolders.ErrReadOnly) {
		t.Fatalf("overwrite: %v", err)
	}
	if entries, _ := os.ReadDir(readonly); len(entries) != 1 {
		t.Fatalf("a read-only folder changed: %v", entries)
	}
}

func TestWindowsJunctionToTheStateIsRefused(t *testing.T) {
	r := newRig(t)
	if err := os.Remove(r.shared); err != nil {
		t.Fatal(err)
	}
	junction(t, r.shared, r.state)
	r.shareOnly(r.shared)
	r.refusedAsGone("")
	if _, err := os.Stat(filepath.Join(r.state, "planted.txt")); err == nil {
		t.Fatal("a file was written into the state directory")
	}
}

func TestWindowsSymbolicLinkToTheStateIsRefused(t *testing.T) {
	r := newRig(t)
	if err := os.Remove(r.shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.state, r.shared); err != nil {
		t.Fatal(err)
	}
	r.shareOnly(r.shared)
	r.refusedAsGone("")
}

func TestWindowsFolderBehindAJunctionedParentIsRefused(t *testing.T) {
	r := newRig(t)
	parent := filepath.Join(r.base, "parent")
	elsewhere := filepath.Join(r.base, "elsewhere")
	for _, dir := range []string{filepath.Join(parent, "folder"), filepath.Join(elsewhere, "folder")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.shareOnly(filepath.Join(parent, "folder"))
	if _, err := r.client.List(context.Background(), readWriteID, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	junction(t, parent, elsewhere)
	r.refusedAsGone("")
}

func TestWindowsFolderOnAVolumeMountPointIsRefused(t *testing.T) {
	r := newRig(t)
	mount := filepath.Join(r.base, "mounted")
	if err := os.Mkdir(mount, 0o700); err != nil {
		t.Fatal(err)
	}
	mountPath, err := windows.UTF16PtrFromString(mount + `\`)
	if err != nil {
		t.Fatal(err)
	}
	drive := filepath.VolumeName(mount) + `\`
	root, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		t.Fatal(err)
	}
	var volume [windows.MAX_PATH]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(root, &volume[0], uint32(len(volume))); err != nil {
		t.Fatal(err)
	}
	if err := windows.SetVolumeMountPoint(mountPath, &volume[0]); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.DeleteVolumeMountPoint(mountPath); err != nil {
			t.Fatal(err)
		}
	}()
	r.shareOnly(mount)
	r.refusedAsGone("")
}

func TestWindowsFolderAboveAndBelowTheStateAreRefused(t *testing.T) {
	r := newRig(t)
	r.shareOnly(r.base)
	r.refusedAsGone("state")
	inside := filepath.Join(r.state, "inner")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	r.shareOnly(inside)
	r.refusedAsGone("")
}

func TestWindowsAlternateStreamsAndReservedNamesAreRefused(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "a.txt", "plain")
	if err := os.WriteFile(filepath.Join(r.shared, "a.txt")+":hidden", []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, name := range []string{"a.txt:hidden", "a.txt::$DATA", "a.txt:hidden:$DATA", "NUL", "con.txt", "COM1", "a.txt.", "a.txt ", "dir\\a.txt"} {
		if _, err := r.client.Read(ctx, readWriteID, name, 0, 10); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("read %q: %v", name, err)
		}
		if _, err := r.client.List(ctx, readWriteID, name); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("list %q: %v", name, err)
		}
		if _, err := upload(r, readWriteID, name, []byte("x"), true); err == nil {
			t.Errorf("upload %q was accepted", name)
		}
	}
	if got, err := os.ReadFile(filepath.Join(r.shared, "a.txt")); err != nil || string(got) != "plain" {
		t.Fatalf("a.txt holds %q, %v", got, err)
	}
}

func TestWindowsFolderPathsNeedADriveAndPlainNames(t *testing.T) {
	for _, path := range []string{`\\server\share\folder`, `\\?\C:\folder`, `C:\folder:stream`, `C:\NUL`, `C:\folder\con.txt`, `C:\folder.`, `C:\`} {
		folder := nodefolders.Folder{ID: readWriteID, Label: "x", Path: path}
		if folder.Check() == nil {
			t.Errorf("%q was accepted", path)
		}
	}
	if err := (nodefolders.Folder{ID: readWriteID, Label: "x", Path: `C:\Users\someone\My~Docs`}).Check(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsFolderBehindALinkInAMiddleComponentIsRefused(t *testing.T) {
	r := newRig(t)
	real := filepath.Join(r.base, "real")
	if err := os.MkdirAll(filepath.Join(real, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, link := range map[string]func(link string){
		"junction": func(link string) { junction(t, link, real) },
		"symlink": func(link string) {
			if err := os.Symlink(real, link); err != nil {
				t.Fatal(err)
			}
		},
	} {
		path := filepath.Join(r.base, "via-"+name)
		link(path)
		r.shareOnly(filepath.Join(path, "inner"))
		r.refusedAsGone("")
	}
}

func shortName(t *testing.T, path, short string) bool {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "fsutil.exe", "file", "setshortname", path, short).CombinedOutput()
	if err != nil {
		t.Logf("8.3 names are not available on this volume: %v: %s", err, out)
		return false
	}
	return true
}

func TestWindowsFolderNamedByAShortNameIsRefused(t *testing.T) {
	r := newRig(t)
	long := filepath.Join(r.base, "A long folder name")
	if err := os.Mkdir(long, 0o755); err != nil {
		t.Fatal(err)
	}
	if !shortName(t, long, "ALIAS~1") {
		t.Skip("8.3 names are not available on this volume")
	}
	r.shareOnly(filepath.Join(r.base, "ALIAS~1"))
	r.refusedAsGone("")
}

func TestWindowsUploadAreaIsNoWayInByShortNameOrCase(t *testing.T) {
	r := newRig(t)
	if _, err := upload(r, readWriteID, "first.txt", []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	area := filepath.Join(r.shared, nodefolders.ReservedDir)
	names := []string{".TASKTO-UPLOADS", ".Taskto-Uploads"}
	if shortName(t, area, "TSKUPL~1") {
		names = append(names, "TSKUPL~1", "tskupl~1")
	}
	ctx := context.Background()
	for _, name := range names {
		if _, err := r.client.List(ctx, readWriteID, name); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("list %q: %v", name, err)
		}
		if _, err := r.client.Read(ctx, readWriteID, name+"/anything", 0, 10); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("read %q: %v", name, err)
		}
		if _, err := upload(r, readWriteID, name+"/planted.txt", []byte("x"), true); err == nil {
			t.Errorf("upload %q was accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(area, "planted.txt")); err == nil {
		t.Fatal("a file was planted in the upload area")
	}
}

func TestWindowsAdmissionRefusesAResolvedPathThatIsNotTheHeldDirectory(t *testing.T) {
	r := newRig(t)
	root, err := os.OpenRoot(r.shared)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	folder := nodefolders.Folder{ID: readWriteID, Label: "x", Path: r.shared, Write: true}
	if err := r.src.guard.Admit(root, folder); err != nil {
		t.Fatal(err)
	}
	defer nodefolders.SetResolveHeld(func(*os.File) (string, error) { return r.outside, nil })()
	if err := r.src.guard.Admit(root, folder); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("a resolved path of another directory was accepted: %v", err)
	}
}

func TestWindowsCommitNeverPublishesThroughASwappedParent(t *testing.T) {
	r := newRig(t)
	root, err := os.OpenRoot(r.shared)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	data := []byte("payload")
	sum := sha256.Sum256(data)
	spec := nodefolders.UploadSpec{Path: "sub/file.txt", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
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
	sub := filepath.Join(r.shared, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	junction(t, sub, r.outside)
	if _, err := uploads.Commit(context.Background(), root, true, started.ID, "00000000000000000000000000000001"); err == nil {
		t.Fatal("the commit went through a junction")
	}
	if entries, _ := os.ReadDir(r.outside); len(entries) != 0 {
		t.Fatalf("something appeared outside the share: %v", entries)
	}
}

func TestWindowsAdmissionChecksTheHeldDirectoryAndNotTheCurrentPath(t *testing.T) {
	r := newRig(t)
	if err := os.Mkdir(filepath.Join(r.state, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	legit := filepath.Join(r.base, "legit")
	if err := os.MkdirAll(filepath.Join(legit, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(r.base, "alias")
	junction(t, alias, r.state)
	path := filepath.Join(alias, "child")
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	defer nodefolders.SetAdmitPause(func() {
		if err := os.Remove(alias); err != nil {
			t.Error(err)
		}
		if err := os.Rename(legit, alias); err != nil {
			t.Error(err)
		}
	})()
	err = r.src.guard.Admit(root, nodefolders.Folder{ID: readWriteID, Label: "x", Path: path, Write: true})
	if !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("a root held inside the state was admitted after its path was swapped: %v", err)
	}
}
