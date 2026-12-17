package nodefolders_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodefolders"
)

func skipWithoutLinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
}

func (r *rig) shareOnly(path string) {
	r.src.set(nodefolders.Folder{ID: readWriteID, Label: "Projects", Path: path, Write: true})
}

func (r *rig) refusedAsGone(path string) {
	r.t.Helper()
	ctx := context.Background()
	if listed, err := r.client.Folders(ctx); err != nil || len(listed) != 0 {
		r.t.Fatalf("the folder is still listed: %v, %v", listed, err)
	}
	if _, err := r.client.List(ctx, readWriteID, path); !errors.Is(err, nodefolders.ErrFolderGone) {
		r.t.Fatalf("list: %v", err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "credential", 0, 10); !errors.Is(err, nodefolders.ErrFolderGone) {
		r.t.Fatalf("read: %v", err)
	}
	if _, err := upload(r, readWriteID, "planted.txt", []byte("x"), true); !errors.Is(err, nodefolders.ErrFolderGone) {
		r.t.Fatalf("write: %v", err)
	}
}

func TestAFolderReplacedByALinkToTheStateIsRefused(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.client.List(ctx, readWriteID, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.state, r.shared); err != nil {
		t.Fatal(err)
	}
	r.shareOnly(r.shared)
	r.refusedAsGone("")
	if _, err := os.Stat(filepath.Join(r.state, "planted.txt")); err == nil {
		t.Fatal("a file was written into the state directory")
	}
}

func TestAFolderThatHoldsTheStateIsRefused(t *testing.T) {
	r := newRig(t)
	r.shareOnly(r.base)
	r.refusedAsGone("state")
}

func TestAFolderInsideTheStateIsRefused(t *testing.T) {
	r := newRig(t)
	inside := filepath.Join(r.state, "inner")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	r.shareOnly(inside)
	r.refusedAsGone("")
}

func TestAFolderBehindALinkedParentIsRefused(t *testing.T) {
	skipWithoutLinks(t)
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
	if err := os.Symlink(elsewhere, parent); err != nil {
		t.Fatal(err)
	}
	r.refusedAsGone("")
}

func TestAnExistingUploadAreaIsNeverAdoptedNorSweptNorUsed(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	area := filepath.Join(r.shared, nodefolders.ReservedDir)
	r.write(r.shared, nodefolders.ReservedDir+"/notes.txt", "mine")
	r.write(r.shared, nodefolders.ReservedDir+"/inner/deep.txt", "mine too")
	r.write(r.outside, "precious.txt", "precious")
	lookalike := strings.Repeat("a", 32) + ".part"
	r.write(r.shared, nodefolders.ReservedDir+"/"+lookalike, "a user's file that looks like a part")
	linked := strings.Repeat("b", 32) + ".json"
	if err := os.Symlink(filepath.Join(r.outside, "precious.txt"), filepath.Join(area, linked)); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, name := range []string{"notes.txt", "inner/deep.txt", lookalike} {
		if err := os.Chtimes(filepath.Join(area, filepath.FromSlash(name)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := upload(r, readWriteID, "a.txt", []byte("a"), false); !errors.Is(err, nodefolders.ErrStagingForeign) {
		t.Fatalf("an upload into a folder with a foreign upload area: %v", err)
	}
	for name, want := range map[string]string{"notes.txt": "mine", "inner/deep.txt": "mine too", lookalike: "a user's file that looks like a part"} {
		if got, err := os.ReadFile(filepath.Join(area, filepath.FromSlash(name))); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.outside, "precious.txt")); err != nil {
		t.Errorf("a file behind a link was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "a.txt")); err == nil {
		t.Error("a file was written while the upload area was foreign")
	}
	if _, err := os.Stat(filepath.Join(area, "area")); err == nil {
		t.Error("the node marked a folder that was not its own")
	}
}

func TestAnEmptyUploadAreaIsTakenOverAndMarked(t *testing.T) {
	r := newRig(t)
	if err := os.Mkdir(filepath.Join(r.shared, nodefolders.ReservedDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := upload(r, readWriteID, "a.txt", []byte("a"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.shared, nodefolders.ReservedDir, "area")); err != nil {
		t.Fatalf("the area has no mark: %v", err)
	}
}

func TestALinkToTheUploadAreaIsNoWayIn(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	ctx := context.Background()
	if _, err := upload(r, readWriteID, "a.txt", []byte("a"), false); err != nil {
		t.Fatal(err)
	}
	entries := stagedEntries(r)
	if len(entries) != 1 {
		t.Fatalf("the upload area holds %v", entries)
	}
	if err := os.Symlink(nodefolders.ReservedDir, filepath.Join(r.shared, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.shared, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", nodefolders.ReservedDir), filepath.Join(r.shared, "sub", "alias")); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alias", "sub/alias"} {
		if _, err := r.client.List(ctx, readWriteID, alias); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("list of %s: %v", alias, err)
		}
		if _, err := r.client.Read(ctx, readWriteID, alias+"/"+entries[0].Name(), 0, 10); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("read through %s: %v", alias, err)
		}
		if _, err := upload(r, readWriteID, alias+"/x.part", []byte("x"), true); !errors.Is(err, nodefolders.ErrInvalid) {
			t.Errorf("write through %s: %v", alias, err)
		}
	}
}

func TestAnEmptyFileUploads(t *testing.T) {
	r := newRig(t)
	got, err := upload(r, readWriteID, "empty.txt", nil, false)
	if err != nil || got.Size != 0 {
		t.Fatalf("upload %v, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(r.shared, "empty.txt"))
	if err != nil || info.Size() != 0 {
		t.Fatalf("the file: %v, %v", info, err)
	}
}

type lossy struct {
	inner http.RoundTripper
	lost  *bool
}

func (l lossy) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := l.inner.RoundTrip(req)
	if err == nil && *l.lost && strings.HasSuffix(req.URL.Path, "/finish") {
		*l.lost = false
		_ = res.Body.Close()
		return nil, errors.New("the answer was lost")
	}
	return res, err
}

func TestALostFinishAnswerDoesNotTurnASuccessIntoAnExistingFile(t *testing.T) {
	r := newRig(t)
	data := []byte("the bytes that arrived")
	lost := true
	client := nodefolders.NewClient(&http.Client{Transport: lossy{inner: direct{h: r.h, identity: identity}, lost: &lost}}, user)
	got, err := client.Upload(context.Background(), readWriteID, "kept.txt", false, bytes.NewReader(data), int64(len(data)))
	if err != nil || got.Path != "kept.txt" || got.Size != int64(len(data)) {
		t.Fatalf("upload %v, %v", got, err)
	}
	if lost {
		t.Fatal("the answer was never lost")
	}
	if written, _ := os.ReadFile(filepath.Join(r.shared, "kept.txt")); !bytes.Equal(written, data) {
		t.Fatalf("the file holds %q", written)
	}
}

func TestAFileCreatedWhileLinkingFailsIsNeverReplaced(t *testing.T) {
	r := newRig(t)
	restore := nodefolders.SetLinkFile(func(_ *os.Root, _, to string) error {
		if err := os.WriteFile(filepath.Join(r.shared, to), []byte("theirs"), 0o644); err != nil {
			t.Error(err)
		}
		return errors.New("links are not supported here")
	})
	defer restore()
	if _, err := upload(r, readWriteID, "race.txt", []byte("ours"), false); !errors.Is(err, nodefolders.ErrExists) {
		t.Fatalf("upload: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "race.txt")); string(got) != "theirs" {
		t.Fatalf("the file holds %q", got)
	}
}

func TestAWriteWithoutLinksStillPlacesTheFile(t *testing.T) {
	r := newRig(t)
	restore := nodefolders.SetLinkFile(func(*os.Root, string, string) error { return errors.New("links are not supported here") })
	defer restore()
	if _, err := upload(r, readWriteID, "plain.txt", []byte("ours"), false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "plain.txt")); string(got) != "ours" {
		t.Fatalf("the file holds %q", got)
	}
	entries, _ := os.ReadDir(filepath.Join(r.shared, nodefolders.ReservedDir))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("a part is left: %s", e.Name())
		}
	}
}

func TestADirectoryThatIsNotTheOneNamedIsRefused(t *testing.T) {
	r := newRig(t)
	root, err := os.OpenRoot(r.outside)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	named := nodefolders.Folder{ID: readWriteID, Label: "Projects", Path: r.shared, Write: true}
	if err := r.src.Guard().Admit(root, named); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("admitted another directory than the one named: %v", err)
	}
}

func TestAFolderReplacedByALinkToAnotherFolderIsRefused(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	r.write(r.outside, "secret.txt", "secret")
	if err := os.Remove(r.shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.outside, r.shared); err != nil {
		t.Fatal(err)
	}
	if _, err := r.client.Read(context.Background(), readWriteID, "secret.txt", 0, 10); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("read through a replaced folder: %v", err)
	}
}

func TestAnUploadIsPublishedOnlyByTheCommitAndTheGateCanRefuseIt(t *testing.T) {
	r := newRig(t)
	data := []byte("held back")
	refused := errors.New("not shared any more")
	var gated int
	client := r.client.WithCommitGate(func(_ context.Context, _ func() error) error {
		gated++
		return refused
	})
	if _, err := client.Upload(context.Background(), readWriteID, "held.txt", false, bytes.NewReader(data), int64(len(data))); !errors.Is(err, refused) {
		t.Fatalf("upload: %v", err)
	}
	if gated != 1 {
		t.Fatalf("the gate ran %d times", gated)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "held.txt")); err == nil {
		t.Fatal("the file was published without the commit")
	}
	open := r.client.WithCommitGate(func(_ context.Context, send func() error) error { return send() })
	if got, err := open.Upload(context.Background(), readWriteID, "held.txt", false, bytes.NewReader(data), int64(len(data))); err != nil || got.Size != int64(len(data)) {
		t.Fatalf("upload after the gate opened: %v, %v", got, err)
	}
	if written, _ := os.ReadFile(filepath.Join(r.shared, "held.txt")); !bytes.Equal(written, data) {
		t.Fatalf("the file holds %q", written)
	}
}

func TestACommitOfAnUploadNobodyVerifiedPublishesNothing(t *testing.T) {
	r := newRig(t)
	data := []byte("never verified")
	sum := sha256.Sum256(data)
	spec := nodefolders.UploadSpec{Path: "raw.txt", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(body))
		req.Header.Set(nodefolders.IdentityHeader, identity)
		req.Header.Set(nodefolders.AttemptHeader, strings.Repeat("c", 32))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		return rec
	}
	base := "/folders/users/7/" + readWriteID + "/uploads"
	rec := post(base, `{"path":"raw.txt","size":`+strconv.Itoa(len(data))+`,"sha256":"`+spec.SHA256+`","overwrite":false}`)
	var started nodefolders.UploadState
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &started) != nil {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	put := httptest.NewRequestWithContext(context.Background(), http.MethodPut, base+"/"+started.ID, bytes.NewReader(data))
	put.Header.Set(nodefolders.IdentityHeader, identity)
	put.Header.Set("Content-Range", "bytes 0-"+strconv.Itoa(len(data)-1)+"/"+strconv.Itoa(len(data)))
	put.ContentLength = int64(len(data))
	appended := httptest.NewRecorder()
	r.h.ServeHTTP(appended, put)
	if appended.Code != http.StatusOK {
		t.Fatalf("append: %d %s", appended.Code, appended.Body)
	}
	if rec := post(base+"/"+started.ID+"/commit", ""); rec.Code == http.StatusOK {
		t.Fatalf("a commit with no finish: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "raw.txt")); err == nil {
		t.Fatal("the file was published by a commit nobody verified")
	}
	if rec := post(base+"/"+started.ID+"/finish", ""); rec.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "raw.txt")); err == nil {
		t.Fatal("the file was published by the verification")
	}
	if rec := post(base+"/"+started.ID+"/commit", ""); rec.Code != http.StatusOK {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body)
	}
	if written, _ := os.ReadFile(filepath.Join(r.shared, "raw.txt")); !bytes.Equal(written, data) {
		t.Fatalf("the file holds %q", written)
	}
}

func TestAdmissionChecksTheHeldDirectoryAndNotTheCurrentPath(t *testing.T) {
	skipWithoutLinks(t)
	r := newRig(t)
	if err := os.Mkdir(filepath.Join(r.state, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	legit := filepath.Join(r.base, "legit")
	if err := os.MkdirAll(filepath.Join(legit, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(r.base, "alias")
	if err := os.Symlink(r.state, alias); err != nil {
		t.Fatal(err)
	}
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

func TestASearchOnlyAncestorDoesNotStopAFolderBelowIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	r := newRig(t)
	ancestor := filepath.Join(r.base, "search")
	folder := filepath.Join(ancestor, "folder")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ancestor, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ancestor, 0o755) })
	r.shareOnly(folder)
	if _, err := r.client.List(context.Background(), readWriteID, ""); err != nil {
		t.Fatalf("a folder below a directory that can only be searched: %v", err)
	}
}
