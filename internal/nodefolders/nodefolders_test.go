package nodefolders_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodefolders"
)

const (
	user     = int64(7)
	identity = "0123456789abcdef0123456789abcdef"
)

type source struct {
	mu      sync.Mutex
	folders []nodefolders.Folder
	guard   *nodefolders.Guard
}

func (s *source) Guard() *nodefolders.Guard { return s.guard }

func (s *source) Folders() ([]nodefolders.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]nodefolders.Folder(nil), s.folders...), nil
}

func (s *source) set(folders ...nodefolders.Folder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.folders = folders
}

type direct struct {
	h        http.Handler
	identity string
	fail     func(*http.Request) error
}

func (d direct) RoundTrip(req *http.Request) (*http.Response, error) {
	if d.fail != nil {
		if err := d.fail(req); err != nil {
			return nil, err
		}
	}
	req = req.Clone(req.Context())
	if d.identity != "" {
		req.Header.Set(nodefolders.IdentityHeader, d.identity)
	}
	rec := httptest.NewRecorder()
	d.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

type rig struct {
	t       *testing.T
	src     *source
	h       http.Handler
	client  *nodefolders.Client
	shared  string
	outside string
	base    string
	state   string
}

const (
	readOnlyID  = "00000000000000a1"
	readWriteID = "00000000000000b2"
)

func newRig(t *testing.T, opts ...nodefolders.Option) *rig {
	t.Helper()
	base := t.TempDir()
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, src: &source{}, base: base, shared: filepath.Join(base, "shared"), outside: filepath.Join(base, "outside"), state: filepath.Join(base, "state")}
	for _, dir := range []string{r.shared, r.outside, r.state, filepath.Join(base, "readonly")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(r.state, "credential"), []byte("pairing secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateRoot, err := os.OpenRoot(r.state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stateRoot.Close() })
	r.src.guard = nodefolders.NewGuard(stateRoot, r.state)
	r.src.set(
		nodefolders.Folder{ID: readWriteID, Label: "Projects", Path: r.shared, Write: true},
		nodefolders.Folder{ID: readOnlyID, Label: "Reference", Path: filepath.Join(base, "readonly")},
	)
	h, err := nodefolders.NewNodeHandler(r.src, cliowner.Account{User: user, Identity: identity}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	r.h = h
	r.client = r.as(user, identity)
	return r
}

func (r *rig) as(asUser int64, asIdentity string) *nodefolders.Client {
	return nodefolders.NewClient(&http.Client{Transport: direct{h: r.h, identity: asIdentity}}, asUser)
}

func (r *rig) write(dir, name, content string) {
	r.t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func upload(r *rig, folder, path string, data []byte, overwrite bool) (nodefolders.FileState, error) {
	return r.client.Upload(context.Background(), folder, path, overwrite, bytes.NewReader(data), int64(len(data)))
}

func TestAFolderListsReadsAndWritesInsideItself(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "notes/today.txt", "hello")
	ctx := context.Background()
	folders, err := r.client.Folders(ctx)
	if err != nil || len(folders) != 2 || folders[0].Label != "Projects" || !folders[0].Write || folders[1].Write {
		t.Fatalf("folders %v, %v", folders, err)
	}
	list, err := r.client.List(ctx, readWriteID, "notes")
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "today.txt" || list.Entries[0].Size != 5 {
		t.Fatalf("list %v, %v", list, err)
	}
	part, err := r.client.Read(ctx, readWriteID, "notes/today.txt", 1, 3)
	if err != nil || string(part.Data) != "ell" || part.Size != 5 {
		t.Fatalf("read %q %d, %v", part.Data, part.Size, err)
	}
	state, err := upload(r, readWriteID, "out/new.txt", []byte("written"), false)
	if err != nil || state.Path != "out/new.txt" || state.Size != 7 {
		t.Fatalf("upload %v, %v", state, err)
	}
	got, err := os.ReadFile(filepath.Join(r.shared, "out", "new.txt"))
	if err != nil || string(got) != "written" {
		t.Fatalf("the file holds %q, %v", got, err)
	}
}

func TestAPathOutsideEveryFolderIsRefused(t *testing.T) {
	r := newRig(t)
	r.write(r.outside, "secret.txt", "secret")
	r.write(filepath.Dir(r.shared), "sibling.txt", "sibling")
	ctx := context.Background()
	for _, path := range []string{"..", "../outside/secret.txt", "../sibling.txt", "a/../../sibling.txt", "/etc/passwd", filepath.Join(r.outside, "secret.txt"), "a\\..\\..\\sibling.txt", "./x", "a//b", "a/./b", strings.Repeat("a/", 600)} {
		if _, err := r.client.List(ctx, readWriteID, path); err == nil {
			t.Errorf("list of %q was answered", path)
		}
		if _, err := r.client.Read(ctx, readWriteID, path, 0, 10); err == nil {
			t.Errorf("read of %q was answered", path)
		}
		if _, err := upload(r, readWriteID, path, []byte("x"), true); err == nil {
			t.Errorf("write of %q was answered", path)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(filepath.Dir(r.shared), "sibling.txt")); string(got) != "sibling" {
		t.Fatalf("a file beside the folder changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(r.shared), "x")); err == nil {
		t.Fatal("a file was created beside the folder")
	}
}

func TestAFolderTheNodeDoesNotHoldIsRefused(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"0000000000000099", "../x", "", "ZZZZZZZZZZZZZZZZ"} {
		if _, err := r.client.List(context.Background(), id, ""); !errors.Is(err, nodefolders.ErrFolderGone) && !errors.Is(err, nodefolders.ErrBadNode) {
			t.Errorf("folder %q: %v", id, err)
		}
	}
}

func TestALinkOutOfAFolderIsNotFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	r := newRig(t)
	r.write(r.outside, "secret.txt", "secret")
	r.write(r.outside, "deep/inner.txt", "inner")
	if err := os.Symlink(r.outside, filepath.Join(r.shared, "dir-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r.outside, "secret.txt"), filepath.Join(r.shared, "file-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside/secret.txt", filepath.Join(r.shared, "relative-link")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	list, err := r.client.List(ctx, readWriteID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list.Entries {
		if strings.HasSuffix(e.Name, "-link") && (e.Kind != nodefolders.KindLink || e.Size != 0) {
			t.Errorf("%s is listed as %s of %d bytes", e.Name, e.Kind, e.Size)
		}
	}
	for _, path := range []string{"dir-link", "dir-link/deep", "dir-link/secret.txt", "file-link", "relative-link"} {
		if _, err := r.client.List(ctx, readWriteID, path); !errors.Is(err, nodefolders.ErrOutside) && !errors.Is(err, nodefolders.ErrNotDir) {
			t.Errorf("list of %q: %v", path, err)
		}
		if _, err := r.client.Read(ctx, readWriteID, path, 0, 10); !errors.Is(err, nodefolders.ErrOutside) && !errors.Is(err, nodefolders.ErrNotFile) {
			t.Errorf("read of %q: %v", path, err)
		}
	}
	for _, path := range []string{"dir-link/planted.txt", "dir-link/deep/planted.txt", "dir-link/new/planted.txt"} {
		if _, err := upload(r, readWriteID, path, []byte("planted"), true); err == nil {
			t.Errorf("write through %q was accepted", path)
		}
	}
	if _, err := upload(r, readWriteID, "file-link", []byte("replaced"), true); err != nil {
		t.Logf("overwrite of a link: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.outside, "secret.txt")); string(got) != "secret" {
		t.Fatalf("a file outside the folder changed through a link: %q", got)
	}
	for _, name := range []string{"planted.txt", "deep/planted.txt", "new"} {
		if _, err := os.Lstat(filepath.Join(r.outside, filepath.FromSlash(name))); err == nil {
			t.Fatalf("%s was created outside the folder", name)
		}
	}
}

func TestAnotherPersonsRequestIsRefused(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "mine.txt", "mine")
	ctx := context.Background()
	cases := map[string]*nodefolders.Client{
		"another user":        r.as(user+1, identity),
		"another identity":    r.as(user, "fedcba9876543210fedcba9876543210"),
		"no identity":         r.as(user, ""),
		"both of another one": r.as(user+1, "fedcba9876543210fedcba9876543210"),
	}
	for name, client := range cases {
		if _, err := client.Folders(ctx); err == nil {
			t.Errorf("%s: the folders were listed", name)
		}
		if _, err := client.List(ctx, readWriteID, ""); err == nil {
			t.Errorf("%s: a folder was listed", name)
		}
		if _, err := client.Read(ctx, readWriteID, "mine.txt", 0, 4); err == nil {
			t.Errorf("%s: a file was read", name)
		}
		if _, err := client.Upload(ctx, readWriteID, "planted.txt", true, strings.NewReader("x"), 1); err == nil {
			t.Errorf("%s: a file was written", name)
		}
	}
	if _, err := os.Stat(filepath.Join(r.shared, "planted.txt")); err == nil {
		t.Fatal("another person's write reached the folder")
	}
}

func TestARemovedFolderIsRefusedAtOnce(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "a.txt", "a")
	ctx := context.Background()
	if _, err := r.client.Read(ctx, readWriteID, "a.txt", 0, 1); err != nil {
		t.Fatal(err)
	}
	r.src.set(nodefolders.Folder{ID: readOnlyID, Label: "Reference", Path: filepath.Join(filepath.Dir(r.shared), "readonly")})
	if _, err := r.client.List(ctx, readWriteID, ""); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("list: %v", err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "a.txt", 0, 1); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("read: %v", err)
	}
	if _, err := upload(r, readWriteID, "b.txt", []byte("b"), false); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("write: %v", err)
	}
	folders, err := r.client.Folders(ctx)
	if err != nil || len(folders) != 1 || folders[0].ID != readOnlyID {
		t.Fatalf("folders %v, %v", folders, err)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "b.txt")); err == nil {
		t.Fatal("a removed folder took a write")
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(r.shared), "readonly")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.client.List(ctx, readOnlyID, ""); !errors.Is(err, nodefolders.ErrFolderGone) {
		t.Fatalf("a folder that is gone from the disk: %v", err)
	}
}

func TestAReadOnlyFolderTakesNoWrite(t *testing.T) {
	r := newRig(t)
	r.write(filepath.Join(filepath.Dir(r.shared), "readonly"), "a.txt", "a")
	if got, err := r.client.Read(context.Background(), readOnlyID, "a.txt", 0, 1); err != nil || string(got.Data) != "a" {
		t.Fatalf("read %v, %v", got, err)
	}
	if _, err := upload(r, readOnlyID, "b.txt", []byte("b"), true); !errors.Is(err, nodefolders.ErrReadOnly) {
		t.Fatalf("write: %v", err)
	}
	if _, err := upload(r, readOnlyID, "a.txt", []byte("changed"), true); !errors.Is(err, nodefolders.ErrReadOnly) {
		t.Fatalf("overwrite: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(filepath.Dir(r.shared), "readonly", "a.txt")); string(got) != "a" {
		t.Fatalf("a read-only folder changed: %q", got)
	}
	entries, _ := os.ReadDir(filepath.Join(filepath.Dir(r.shared), "readonly"))
	if len(entries) != 1 {
		t.Fatalf("a read-only folder grew a staging area: %v", entries)
	}
}

func TestAWriteNeverReplacesWithoutSayingSo(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "keep.txt", "original")
	if _, err := upload(r, readWriteID, "keep.txt", []byte("other"), false); !errors.Is(err, nodefolders.ErrExists) {
		t.Fatalf("a write over a file: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "keep.txt")); string(got) != "original" {
		t.Fatalf("the file holds %q", got)
	}
	if _, err := upload(r, readWriteID, "keep.txt", []byte("other"), true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(r.shared, "keep.txt")); string(got) != "other" {
		t.Fatalf("the file holds %q", got)
	}
	if err := os.Mkdir(filepath.Join(r.shared, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := upload(r, readWriteID, "dir", []byte("x"), true); !errors.Is(err, nodefolders.ErrNotFile) {
		t.Fatalf("a write over a folder: %v", err)
	}
}

func TestTheUploadAreaIsHiddenAndNeverReachable(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := upload(r, readWriteID, "a.txt", []byte("a"), false); err != nil {
		t.Fatal(err)
	}
	list, err := r.client.List(ctx, readWriteID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list.Entries {
		if e.Name == nodefolders.ReservedDir {
			t.Fatal("the upload area is listed")
		}
	}
	for _, path := range []string{nodefolders.ReservedDir, nodefolders.ReservedDir + "/x.part", "sub/" + nodefolders.ReservedDir} {
		if _, err := r.client.List(ctx, readWriteID, path); err == nil {
			t.Errorf("list of %q was answered", path)
		}
		if _, err := upload(r, readWriteID, path, []byte("x"), true); err == nil {
			t.Errorf("write of %q was answered", path)
		}
	}
}

func TestALargeFileUploadsInChunksAndResumesAtTheHeldOffset(t *testing.T) {
	r := newRig(t)
	data := make([]byte, 17<<20+123)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	spec := nodefolders.UploadSpec{Path: "big/file.bin", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	var requests []string
	var mu sync.Mutex
	puts, cut := 0, true
	client := nodefolders.NewClient(&http.Client{Transport: direct{h: r.h, identity: identity, fail: func(req *http.Request) error {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, req.Method+" "+req.URL.Path[strings.LastIndex(req.URL.Path, "/uploads"):])
		if req.Method == http.MethodPut {
			if puts++; cut && puts == 2 {
				cut = false
				return errors.New("the tunnel dropped")
			}
		}
		return nil
	}}}, user)
	got, err := client.Upload(context.Background(), readWriteID, spec.Path, false, bytes.NewReader(data), int64(len(data)))
	if err != nil || got.SHA256 != spec.SHA256 || got.Size != spec.Size {
		t.Fatalf("upload %v, %v", got, err)
	}
	written, err := os.ReadFile(filepath.Join(r.shared, "big", "file.bin"))
	if err != nil || !bytes.Equal(written, data) {
		t.Fatalf("the file differs: %v", err)
	}
	var starts int
	for _, line := range requests {
		if line == "POST /uploads" {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("the upload started %d times: %v", starts, requests)
	}
	if entries := stagedEntries(r); len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".done") {
		t.Fatalf("the upload area holds %v", entries)
	}
	if again, err := client.Upload(context.Background(), readWriteID, spec.Path, true, bytes.NewReader(data), int64(len(data))); err != nil || again != got {
		t.Fatalf("the same upload again: %v, %v", again, err)
	}
}

func TestAnUploadWithAWrongHashIsRefusedAtFinish(t *testing.T) {
	r := newRig(t)
	data := []byte("the real bytes")
	h := r.h
	r.h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPut {
			req.Body = readCloser{bytes.NewReader(bytes.Repeat([]byte("x"), len(data)))}
		}
		h.ServeHTTP(w, req)
	})
	client := r.as(user, identity)
	if _, err := client.Upload(context.Background(), readWriteID, "x.txt", false, bytes.NewReader(data), int64(len(data))); !errors.Is(err, nodefolders.ErrUploadHash) {
		t.Fatalf("a body that is not the declared hash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.shared, "x.txt")); err == nil {
		t.Fatal("bytes with a wrong hash were published")
	}
	if entries := stagedEntries(r); len(entries) != 0 {
		t.Fatalf("the upload area holds %v", entries)
	}
}

func stagedEntries(r *rig) []os.DirEntry {
	entries, _ := os.ReadDir(filepath.Join(r.shared, nodefolders.ReservedDir))
	var own []os.DirEntry
	for _, e := range entries {
		if e.Name() != "area" {
			own = append(own, e)
		}
	}
	return own
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

func TestAReadWhoseBytesDoNotMatchTheirHashIsRefusedByTheClient(t *testing.T) {
	r := newRig(t)
	r.write(r.shared, "a.txt", "0123456789")
	h := r.h
	r.h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		res := rec.Result()
		for k, v := range res.Header {
			w.Header()[k] = v
		}
		body := rec.Body.Bytes()
		if len(body) > 0 {
			body[0] ^= 1
		}
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(body)
	})
	if _, err := r.as(user, identity).Read(context.Background(), readWriteID, "a.txt", 0, 10); !errors.Is(err, nodefolders.ErrBadNode) {
		t.Fatalf("a changed read: %v", err)
	}
}

func TestADownloadStreamsChunksAndChecksThem(t *testing.T) {
	r := newRig(t)
	data := make([]byte, 9<<20+7)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.shared, "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	got, err := r.client.Download(context.Background(), readWriteID, "big.bin", &out)
	sum := sha256.Sum256(data)
	if err != nil || got.Size != int64(len(data)) || got.SHA256 != hex.EncodeToString(sum[:]) || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("download %v, %v", got, err)
	}
	empty := filepath.Join(r.shared, "empty")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if got, err := r.client.Download(context.Background(), readWriteID, "empty", &out); err != nil || got.Size != 0 || out.Len() != 0 {
		t.Fatalf("an empty download %v, %v", got, err)
	}
}

func TestADownloadOfAFileThatChangesIsRefused(t *testing.T) {
	r := newRig(t)
	if err := os.WriteFile(filepath.Join(r.shared, "big.bin"), make([]byte, 9<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	h := r.h
	reads := 0
	r.h = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/read") {
			if reads++; reads == 2 {
				_ = os.WriteFile(filepath.Join(r.shared, "big.bin"), make([]byte, 10<<20), 0o644)
			}
		}
		h.ServeHTTP(w, req)
	})
	var out bytes.Buffer
	if _, err := r.as(user, identity).Download(context.Background(), readWriteID, "big.bin", &out); !errors.Is(err, nodefolders.ErrChanged) {
		t.Fatalf("a file that grew while it was read: %v", err)
	}
}

func TestOnlyRegularFilesAreRead(t *testing.T) {
	r := newRig(t)
	if err := os.Mkdir(filepath.Join(r.shared, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := r.client.Read(ctx, readWriteID, "dir", 0, 1); !errors.Is(err, nodefolders.ErrNotFile) {
		t.Fatalf("a folder read as a file: %v", err)
	}
	r.write(r.shared, "f.txt", "f")
	if _, err := r.client.List(ctx, readWriteID, "f.txt"); !errors.Is(err, nodefolders.ErrNotDir) {
		t.Fatalf("a file listed as a folder: %v", err)
	}
	if _, err := r.client.Read(ctx, readWriteID, "f.txt", 5, 1); err == nil {
		t.Fatal("a read past the end was answered")
	}
	if _, err := r.client.Read(ctx, readWriteID, "", 0, 1); err == nil {
		t.Fatal("the folder itself was read")
	}
}

func TestTheHandlerNeedsASourceAndAPairedAccount(t *testing.T) {
	if _, err := nodefolders.NewNodeHandler(nil, cliowner.Account{User: 1, Identity: "x"}); err == nil {
		t.Fatal("a handler with no source")
	}
	if _, err := nodefolders.NewNodeHandler(&source{}, cliowner.Account{}); err == nil {
		t.Fatal("a handler with no account")
	}
}

func TestOnlyTheHandlersOwnRoutesAndMethodsAnswer(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodDelete, "/folders/users/7/" + readWriteID + "/list"},
		{http.MethodGet, "/folders/users/7/" + readWriteID + "/read"},
		{http.MethodPost, "/folders/users/7"},
		{http.MethodGet, "/folders/users/7?folder=x"},
		{http.MethodPost, "/folders/users/7/" + readWriteID + "/list?x=1"},
		{http.MethodPost, "/folders/users/7/" + readWriteID + "/remove"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"path":""}`))
		req.Header.Set(nodefolders.IdentityHeader, identity)
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			t.Errorf("%s %s was answered", tc.method, tc.path)
		}
	}
}

func TestRelativePaths(t *testing.T) {
	ok := []string{"", "a", "a/b.txt", "a b/c", "dots.in.name/..hidden"}
	for _, p := range ok {
		if _, err := nodefolders.Relative(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	bad := []string{"/", "/a", "a/", "..", "a/..", "../a", "a/.", "a//b", "a\\b", "a\x00b", nodefolders.ReservedDir, "x/" + nodefolders.ReservedDir + "/y", "\xff"}
	for _, p := range bad {
		if _, err := nodefolders.Relative(p); err == nil {
			t.Errorf("%q was accepted", p)
		}
	}
}

func TestFolderChecks(t *testing.T) {
	good := nodefolders.Folder{ID: "0123456789abcdef", Label: "Projects", Path: filepath.Join(t.TempDir(), "p")}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*nodefolders.Folder){
		"short id":      func(f *nodefolders.Folder) { f.ID = "abc" },
		"upper id":      func(f *nodefolders.Folder) { f.ID = "0123456789ABCDEF" },
		"empty label":   func(f *nodefolders.Folder) { f.Label = "" },
		"padded label":  func(f *nodefolders.Folder) { f.Label = " x" },
		"control label": func(f *nodefolders.Folder) { f.Label = "a\nb" },
		"bidi label":    func(f *nodefolders.Folder) { f.Label = "a\u202eb" },
		"long label":    func(f *nodefolders.Folder) { f.Label = strings.Repeat("x", 65) },
		"relative path": func(f *nodefolders.Folder) { f.Path = "projects" },
		"unclean path":  func(f *nodefolders.Folder) { f.Path = good.Path + "/../p" },
		"root":          func(f *nodefolders.Folder) { f.Path = string(filepath.Separator) },
		"nul":           func(f *nodefolders.Folder) { f.Path = good.Path + "\x00" },
	} {
		f := good
		mutate(&f)
		if f.Check() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestOverlap(t *testing.T) {
	base := filepath.Join(string(filepath.Separator), "home", "a")
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{base, filepath.Join(base, "state"), true},
		{filepath.Join(base, "state"), base, true},
		{base, base, true},
		{filepath.Join(base, "x"), filepath.Join(base, "xy"), false},
		{filepath.Join(base, "x"), filepath.Join(base, "y"), false},
	} {
		if got := nodefolders.Overlaps(tc.a, tc.b); got != tc.want {
			t.Errorf("%s and %s: %v", tc.a, tc.b, got)
		}
	}
}
