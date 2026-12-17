//go:build unix

package cliworker_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

func shaOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func payload(n int, seed int) []byte {
	b := make([]byte, 0, n+sha256.Size)
	for i := 0; len(b) < n; i++ {
		h := sha256.Sum256(fmt.Appendf(nil, "%d-%d", seed, i))
		b = append(b, h[:]...)
	}
	return b[:n]
}

func (f *nodeFiles) start(t *testing.T, path string, data []byte) cliworker.UploadState {
	t.Helper()
	st, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: path, Size: int64(len(data)), SHA256: shaOf(data)})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return st
}

func (f *nodeFiles) append(t *testing.T, id string, offset int64, total int, chunk []byte) (int64, error) {
	t.Helper()
	return f.n.client.UploadAppend(context.Background(), nacct(1), conv, id, offset, int64(total), chunk)
}

func (f *nodeFiles) finish(id string) (cliworker.FileState, error) {
	return f.n.client.UploadFinish(context.Background(), nacct(1), conv, id)
}

func (f *nodeFiles) upload(t *testing.T, path string, data []byte) cliworker.FileState {
	t.Helper()
	st := f.start(t, path, data)
	for off := int64(0); off < int64(len(data)); {
		end := min(off+3000, int64(len(data)))
		next, err := f.append(t, st.ID, off, len(data), data[off:end])
		if err != nil {
			t.Fatalf("append at %d: %v", off, err)
		}
		off = next
	}
	res, err := f.finish(st.ID)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	return res
}

func (f *nodeFiles) partial() string {
	return filepath.Join(filepath.Dir(f.conv), ".partial", filepath.Base(f.conv))
}

func partialNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestNodeUploadPlacesTheCheckedFileInTheFilesFolder(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(10_000, 1)
	res := f.upload(t, "My files/big/a.bin", data)
	if res.Path != "My files/big/a.bin" || res.Size != int64(len(data)) || res.SHA256 != shaOf(data) || res.MTime == 0 {
		t.Fatalf("result = %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(f.files, "My files/big/a.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file: %v", err)
	}
	if fi, _ := os.Stat(filepath.Join(f.files, "My files/big/a.bin")); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if names := partialNames(t, f.partial()); len(names) != 0 {
		t.Errorf("partial leftovers: %v", names)
	}
	again := f.collect(t, []cliworker.FileState{res})
	if len(again.files) != 0 || len(again.report.Gone) != 0 {
		t.Errorf("a collect with the upload's state found changes: %+v", again)
	}
}

func TestNodeUploadOfAnEmptyFileNeedsNoChunk(t *testing.T) {
	f := newNodeFiles(t)
	res := f.upload(t, "empty.bin", nil)
	if res.Size != 0 || res.SHA256 != shaOf(nil) {
		t.Fatalf("result = %+v", res)
	}
}

func TestNodeUploadAtAnotherOffsetIsAConflictThatCarriesTheHeldOffset(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(9000, 2)
	st := f.start(t, "a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data[:4000]); err != nil {
		t.Fatal(err)
	}
	for _, off := range []int64{0, 1, 3999, 4001, 8000} {
		_, err := f.append(t, st.ID, off, len(data), data[off:off+100])
		var held *cliworker.UploadOffsetError
		if !errors.As(err, &held) || held.Held != 4000 || !errors.Is(err, cliworker.ErrUploadOffset) {
			t.Errorf("offset %d: %v", off, err)
		}
	}
	again, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: "a.bin", Size: int64(len(data)), SHA256: shaOf(data)})
	if err != nil || again.ID != st.ID || again.Offset != 4000 {
		t.Fatalf("a second start = %+v, %v", again, err)
	}
	_, err = f.finish(st.ID)
	var held *cliworker.UploadOffsetError
	if !errors.As(err, &held) || held.Held != 4000 {
		t.Fatalf("finish of half a file: %v", err)
	}
}

func TestNodeUploadWithAWrongHashIsRefusedAndTheBytesAreDeleted(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(5000, 3)
	other := payload(5000, 4)
	st, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: "a.bin", Size: 5000, SHA256: shaOf(data)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.append(t, st.ID, 0, 5000, other); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrUploadHash) {
		t.Fatalf("finish: %v", err)
	}
	if names := partialNames(t, f.partial()); len(names) != 0 {
		t.Errorf("the refused bytes were kept: %v", names)
	}
	if _, err := os.Lstat(filepath.Join(f.files, "a.bin")); err == nil {
		t.Error("the refused file is in the folder")
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrUploadMissing) {
		t.Errorf("a second finish: %v", err)
	}
}

func TestNodeUploadNeverShowsAPartialFileInTheFilesFolder(t *testing.T) {
	f := newNodeFiles(t)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	data := payload(8000, 5)
	st := f.start(t, "dir/a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data[:5000]); err != nil {
		t.Fatal(err)
	}
	var seen []string
	_ = filepath.WalkDir(f.files, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			seen = append(seen, strings.TrimPrefix(p, f.files))
		}
		return nil
	})
	for _, p := range seen {
		if strings.Contains(p, st.ID) || strings.Contains(p, "a.bin") {
			t.Errorf("the files folder shows %s", p)
		}
	}
	got := f.collect(t, nil)
	for p := range got.files {
		if strings.Contains(p, "a.bin") {
			t.Errorf("a collect took %s", p)
		}
	}
	if fi, err := os.Stat(f.partial()); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the partial folder: %v %v", fi, err)
	}
}

func TestNodeUploadRefusesANameTheNamesRulesRefuse(t *testing.T) {
	f := newNodeFiles(t)
	for _, name := range []string{"../escape", "/abs", ".git/config", "a\\b", ".taskto/x", "", ".", "a/../b", "a//b", "tab\tname"} {
		_, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: name, Size: 1, SHA256: shaOf([]byte{1})})
		if err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
	for _, spec := range []cliworker.UploadSpec{
		{Path: "a", Size: -1, SHA256: shaOf(nil)},
		{Path: "a", Size: 1, SHA256: strings.ToUpper(shaOf(nil))},
		{Path: "a", Size: 1, SHA256: "abc"},
	} {
		if _, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, spec); err == nil {
			t.Errorf("%+v was accepted", spec)
		}
	}
	if names := partialNames(t, f.partial()); len(names) != 0 {
		t.Errorf("a refused start left %v", names)
	}
}

func TestNodeUploadRefusesAPlantedLinkOnTheWayAndWritesNothingOutside(t *testing.T) {
	f := newNodeFiles(t)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(f.files, "d")); err != nil {
		t.Fatal(err)
	}
	data := payload(300, 6)
	st := f.start(t, "d/in.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrFilesInvalid) {
		t.Fatalf("finish through a link: %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("a file was written outside the folder: %v", entries)
	}
}

func TestNodeUploadNeverReplacesAFileThatIsThere(t *testing.T) {
	f := newNodeFiles(t)
	f.put(t, nil, map[string]string{"a.bin": "old"})
	data := payload(100, 7)
	st := f.start(t, "a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrUploadExists) {
		t.Fatalf("finish: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.files, "a.bin")); string(b) != "old" {
		t.Errorf("the file was replaced: %q", b)
	}
	if _, err := f.n.client.FilesPut(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), []string{"a.bin"}, tarOf(t, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(st.ID); err != nil {
		t.Fatalf("finish after the removal: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.files, "a.bin")); !bytes.Equal(b, data) {
		t.Error("the upload did not land")
	}
}

func newLimitedNode(t *testing.T, maxUpload, maxStaging int64, now func() time.Time) *nodeFiles {
	t.Helper()
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.MaxUpload, m.MaxStaging = maxUpload, maxStaging
		if now != nil {
			m.Now = now
		}
	})
	n := newNodeAPI(t, h)
	conversation := filepath.Join(realPath(t, h.work), h.pairing(t), "c7")
	return &nodeFiles{h: h, n: n, conv: conversation, files: filepath.Join(conversation, "files")}
}

func (f *nodeFiles) startSized(path string, size int64, seed int) (cliworker.UploadState, error) {
	return f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: path, Size: size, SHA256: shaOf([]byte(strconv.Itoa(seed)))})
}

func TestNodeUploadCapsOneFileAndTheOpenUploads(t *testing.T) {
	f := newLimitedNode(t, 1000, 1<<30, nil)
	if _, err := f.startSized("big.bin", 1001, 1); !errors.Is(err, cliworker.ErrFilesLimit) {
		t.Fatalf("over the per-file cap: %v", err)
	}
	if _, err := f.startSized("ok.bin", 1000, 1); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	for i := 1; i < cliworker.MaxOpenUploads; i++ {
		if _, err := f.startSized(fmt.Sprintf("f%d.bin", i), 1, i); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	if _, err := f.startSized("one-too-many.bin", 1, 99); !errors.Is(err, cliworker.ErrUploadFull) {
		t.Fatalf("the ninth upload: %v", err)
	}
}

func TestNodeUploadStagingBudgetIsHeldUntilTheUploadEnds(t *testing.T) {
	f := newLimitedNode(t, 1<<20, 3000, nil)
	a := payload(2000, 8)
	st := f.start(t, "a.bin", a)
	if _, err := f.startSized("b.bin", 1500, 2); !errors.Is(err, cliworker.ErrUploadFull) {
		t.Fatalf("over the budget: %v", err)
	}
	if _, err := f.startSized("c.bin", 1000, 3); err != nil {
		t.Fatalf("what fits: %v", err)
	}
	if _, err := f.append(t, st.ID, 0, len(a), a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(st.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.startSized("b.bin", 1500, 2); err != nil {
		t.Fatalf("after the finish released its share: %v", err)
	}
	if _, err := f.startSized("full.bin", 600, 5); !errors.Is(err, cliworker.ErrUploadFull) {
		t.Fatalf("the budget is spent: %v", err)
	}
}

func TestNodeUploadARefusedHashReleasesTheStagingBudget(t *testing.T) {
	f := newLimitedNode(t, 1<<20, 1000, nil)
	st, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: "a.bin", Size: 1000, SHA256: shaOf([]byte("x"))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.append(t, st.ID, 0, 1000, payload(1000, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.startSized("b.bin", 1, 1); !errors.Is(err, cliworker.ErrUploadFull) {
		t.Fatalf("before: %v", err)
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrUploadHash) {
		t.Fatal(err)
	}
	if _, err := f.startSized("b.bin", 1000, 1); err != nil {
		t.Fatalf("after: %v", err)
	}
}

func TestNodeUploadConcurrentStartsAndRetriesNeverPassTheBudget(t *testing.T) {
	f := newLimitedNode(t, 1<<20, 4000, nil)
	var wg sync.WaitGroup
	var granted, refused atomic.Int32
	ids := sync.Map{}
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := fmt.Sprintf("f%d.bin", i%6)
			st, err := f.startSized(path, 1000, i%6)
			switch {
			case err == nil:
				granted.Add(1)
				ids.Store(st.ID, true)
			case errors.Is(err, cliworker.ErrUploadFull), errors.Is(err, cliworker.ErrBusy):
				refused.Add(1)
			default:
				t.Errorf("start: %v", err)
			}
		}()
	}
	wg.Wait()
	distinct := 0
	ids.Range(func(_, _ any) bool { distinct++; return true })
	if distinct > 4 {
		t.Fatalf("%d uploads of 1000 bytes were open in a budget of 4000", distinct)
	}
	if distinct == 0 {
		t.Fatal("none started")
	}
	if names := partialNames(t, f.partial()); len(names) != distinct*2 {
		t.Errorf("%d files for %d uploads: %v", len(names), distinct, names)
	}
	for i := 0; i < 6; i++ {
		before := distinct
		st, err := f.startSized(fmt.Sprintf("f%d.bin", i), 1000, i)
		if err == nil {
			if _, known := ids.Load(st.ID); !known {
				before++
			}
		}
		if before > 4 {
			t.Fatalf("a retry opened a fifth upload")
		}
	}
}

func TestNodeUploadAnIdleUploadIsRemovedAfterADayWithItsShare(t *testing.T) {
	var offset atomic.Int64
	base := time.Now()
	f := newLimitedNode(t, 1<<20, 1000, func() time.Time { return base.Add(time.Duration(offset.Load())) })
	st, err := f.startSized("a.bin", 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	offset.Store(int64(23 * time.Hour))
	if _, err := f.startSized("b.bin", 1000, 2); !errors.Is(err, cliworker.ErrUploadFull) {
		t.Fatalf("at 23 hours: %v", err)
	}
	if names := partialNames(t, f.partial()); len(names) != 2 {
		t.Fatalf("names at 23 hours: %v", names)
	}
	offset.Store(int64(25 * time.Hour))
	if _, err := f.startSized("b.bin", 1000, 2); err != nil {
		t.Fatalf("at 25 hours: %v", err)
	}
	if _, err := f.append(t, st.ID, 0, 1000, payload(1000, 1)); !errors.Is(err, cliworker.ErrUploadMissing) {
		t.Fatalf("an append to an expired upload: %v", err)
	}
	if names := partialNames(t, f.partial()); len(names) != 2 {
		t.Errorf("names after expiry: %v", names)
	}
}

func TestNodeUploadStartSweepKeepsLiveUploadsAndRemovesExpiredAndStrays(t *testing.T) {
	f := newNodeFiles(t)
	live := payload(2000, 11)
	stale := payload(2000, 12)
	keep := f.start(t, "live.bin", live)
	if _, err := f.append(t, keep.ID, 0, len(live), live[:700]); err != nil {
		t.Fatal(err)
	}
	old := f.start(t, "old.bin", stale)
	if _, err := f.append(t, old.ID, 0, len(stale), stale[:100]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.partial(), strings.Repeat("a", 32)+".part"), []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.partial(), "stray.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.partial(), strings.Repeat("b", 32)+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(f.partial(), old.ID+".part"), past, past); err != nil {
		t.Fatal(err)
	}
	f.h.w.Close()
	h := newNodeAt(t, f.h.state, f.h.work, nil)
	n := newNodeAPI(t, h)
	again := &nodeFiles{h: h, n: n, conv: f.conv, files: f.files}
	names := partialNames(t, f.partial())
	if len(names) != 2 || names[0] != keep.ID+".json" || names[1] != keep.ID+".part" {
		t.Fatalf("after the sweep: %v", names)
	}
	st, err := n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: "live.bin", Size: int64(len(live)), SHA256: shaOf(live)})
	if err != nil || st.ID != keep.ID || st.Offset != 700 {
		t.Fatalf("a restarted start = %+v, %v", st, err)
	}
	if _, err := again.append(t, st.ID, 700, len(live), live[700:]); err != nil {
		t.Fatal(err)
	}
	if _, err := again.finish(st.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.files, "live.bin")); !bytes.Equal(b, live) {
		t.Error("the resumed file differs")
	}
}

func TestNodeUploadsEndWithTheirConversationsFolder(t *testing.T) {
	f := newLimitedNode(t, 1<<20, 1000, nil)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	if _, err := f.startSized("a.bin", 1000, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.startSized("b.bin", 1000, 2); !errors.Is(err, cliworker.ErrUploadFull) {
		t.Fatalf("before: %v", err)
	}
	if removed, err := f.n.client.FilesRemove(context.Background(), nacct(1), conv); err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if _, err := os.Lstat(f.partial()); err == nil {
		t.Error("the partial folder is still there")
	}
	if _, err := f.startSized("b.bin", 1000, 2); err != nil {
		t.Fatalf("after: %v", err)
	}
}

func TestNodeUploadRoutesAreOnlyForTheNodesOwnPerson(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(100, 13)
	st := f.start(t, "a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data); err != nil {
		t.Fatal(err)
	}
	other, impostor := nacct(2), cliowner.Account{User: 1, Identity: cliworker.IdentityForTest(2)}
	spec := cliworker.UploadSpec{Path: "x.bin", Size: 100, SHA256: shaOf(data)}
	for name, a := range map[string]cliowner.Account{"another person": other, "my number, their identity": impostor} {
		if _, err := f.n.client.UploadStart(context.Background(), a, conv, spec); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%s: start: %v", name, err)
		}
		if _, err := f.n.client.UploadAppend(context.Background(), a, conv, st.ID, 0, 100, data); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%s: append: %v", name, err)
		}
		if _, err := f.n.client.UploadFinish(context.Background(), a, conv, st.ID); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%s: finish: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(f.files, "a.bin")); err == nil {
		t.Error("another person's finish placed the file")
	}
	if _, err := f.n.client.UploadAppend(context.Background(), nacct(1), 8, st.ID, 0, 100, data); !errors.Is(err, cliworker.ErrUploadMissing) && !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Errorf("another conversation's upload: %v", err)
	}
	for _, rt := range []struct{ method, path, query string }{
		{"POST", "/files/1/7/uploads", "user=1"},
		{"PUT", "/files/1/7/uploads/" + st.ID, "x=1"},
		{"POST", "/files/1/7/uploads/" + st.ID + "/finish", "user=1"},
	} {
		rec := f.n.do(rt.method, rt.path, rt.query, strings.NewReader("{}"), nacct(1).Identity)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid" {
			t.Errorf("%s %s?%s: %d %s", rt.method, rt.path, rt.query, rec.Code, rec.Body.String())
		}
	}
	for _, rt := range []struct{ method, path string }{
		{"PUT", "/files/1/7/uploads/short"}, {"PUT", "/files/1/7/uploads/" + strings.ToUpper(st.ID)}, {"POST", "/files/1/7/uploads/../finish"},
		{"DELETE", "/files/1/7/uploads/" + st.ID}, {"POST", "/files/1/0/uploads"},
	} {
		if rec := f.n.do(rt.method, rt.path, "", strings.NewReader("{}"), nacct(1).Identity); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d", rt.method, rt.path, rec.Code)
		}
	}
}

func TestNodeUploadAppendNeedsOneExactContentRange(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(100, 14)
	st := f.start(t, "a.bin", data)
	path := "/files/1/7/uploads/" + st.ID
	put := func(ranges []string, length int, body []byte) int {
		req, _ := http.NewRequest(http.MethodPut, "http://x"+path, bytes.NewReader(body))
		req.ContentLength = int64(length)
		req.Header.Set("X-Taskto-Identity", nacct(1).Identity)
		for _, r := range ranges {
			req.Header.Add("Content-Range", r)
		}
		rec := httptest.NewRecorder()
		f.n.handler.ServeHTTP(rec, req)
		return rec.Code
	}
	for name, c := range map[string]struct {
		ranges []string
		length int
		body   []byte
	}{
		"none":             {nil, 10, data[:10]},
		"two":              {[]string{"bytes 0-9/100", "bytes 0-9/100"}, 10, data[:10]},
		"another length":   {[]string{"bytes 0-9/100"}, 9, data[:9]},
		"end before start": {[]string{"bytes 9-0/100"}, 10, data[:10]},
		"past the total":   {[]string{"bytes 95-104/100"}, 10, data[:10]},
		"leading zero":     {[]string{"bytes 00-9/100"}, 10, data[:10]},
		"a unit":           {[]string{"items 0-9/100"}, 10, data[:10]},
		"a star":           {[]string{"bytes */100"}, 10, data[:10]},
		"over a chunk":     {[]string{fmt.Sprintf("bytes 0-%d/100", cliworker.UploadChunk)}, cliworker.UploadChunk + 1, nil},
	} {
		if code := put(c.ranges, c.length, c.body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := put([]string{"bytes 0-9/99"}, 10, data[:10]); code != http.StatusBadRequest {
		t.Errorf("a total that is not the upload's: %d", code)
	}
	if code := put([]string{"bytes 0-9/100"}, 10, data[:10]); code != http.StatusOK {
		t.Errorf("a good range: %d", code)
	}
}

func TestNodeUploadAChunkCutShortKeepsWhatArrivedAndResumesFromIt(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(6000, 15)
	st := f.start(t, "a.bin", data)
	req, _ := http.NewRequest(http.MethodPut, "http://x/files/1/7/uploads/"+st.ID, &shortBody{b: data[:4000], cut: 1500})
	req.ContentLength = 4000
	req.Header.Set("X-Taskto-Identity", nacct(1).Identity)
	req.Header.Set("Content-Range", "bytes 0-3999/6000")
	f.n.handler.ServeHTTP(httptest.NewRecorder(), req)
	again, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: "a.bin", Size: 6000, SHA256: shaOf(data)})
	if err != nil || again.ID != st.ID || again.Offset != 1500 {
		t.Fatalf("after the cut: %+v %v", again, err)
	}
	if _, err := f.append(t, st.ID, 1500, 6000, data[1500:]); err != nil {
		t.Fatal(err)
	}
	if res, err := f.finish(st.ID); err != nil || res.SHA256 != shaOf(data) {
		t.Fatalf("finish: %+v %v", res, err)
	}
}

func TestNodeUploadTwoAppendsAtOnceNeverInterleave(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(4000, 16)
	st := f.start(t, "a.bin", data)
	var wg sync.WaitGroup
	var ok, other atomic.Int32
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.n.client.UploadAppend(context.Background(), nacct(1), conv, st.ID, 0, 4000, data[:2000])
			var held *cliworker.UploadOffsetError
			switch {
			case err == nil:
				ok.Add(1)
			case errors.As(err, &held), errors.Is(err, cliworker.ErrBusy):
				other.Add(1)
			default:
				t.Errorf("append: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d appends won the same offset", ok.Load())
	}
	if _, err := f.append(t, st.ID, 2000, 4000, data[2000:]); err != nil {
		t.Fatal(err)
	}
	if res, err := f.finish(st.ID); err != nil || res.SHA256 != shaOf(data) {
		t.Fatalf("finish: %+v %v", res, err)
	}
}

type shortBody struct {
	b   []byte
	cut int
	n   int
}

func (s *shortBody) Read(p []byte) (int, error) {
	if s.n >= s.cut {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, s.b[s.n:s.cut])
	s.n += n
	return n, nil
}

type cutter struct {
	h    http.Handler
	rng  *rand.Rand
	cuts int
}

func (c *cutter) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	if req.Method == http.MethodPut && req.ContentLength > 1 && c.rng.Intn(2) == 0 {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(&shortBody{b: body, cut: c.rng.Intn(len(body))})
		c.h.ServeHTTP(rec, req)
		c.cuts++
		return nil, errors.New("connection reset")
	}
	c.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestNodeUploadCutAtRandomOffsetsResumesToTheRightHash(t *testing.T) {
	for seed := int64(1); seed <= 6; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			f := newNodeFiles(t)
			cut := &cutter{h: f.n.handler, rng: rand.New(rand.NewSource(seed))}
			client := cliworker.NewRemoteWith(&http.Client{Transport: cut})
			data := payload(30_000+int(seed)*17, int(seed))
			spec := cliworker.UploadSpec{Path: "My files/big.bin", Size: int64(len(data)), SHA256: shaOf(data)}
			ctx := context.Background()
			var id string
			var offset int64
			for round := 0; ; round++ {
				if round > 400 {
					t.Fatal("no end")
				}
				if id == "" {
					st, err := client.UploadStart(ctx, nacct(1), conv, spec)
					if err != nil {
						t.Fatalf("start: %v", err)
					}
					id, offset = st.ID, st.Offset
				}
				if offset == spec.Size {
					res, err := client.UploadFinish(ctx, nacct(1), conv, id)
					if err != nil {
						t.Fatalf("finish: %v", err)
					}
					if res.SHA256 != spec.SHA256 {
						t.Fatalf("result %+v", res)
					}
					break
				}
				next, err := client.UploadAppend(ctx, nacct(1), conv, id, offset, spec.Size, data[offset:min(offset+1500, spec.Size)])
				if err != nil {
					id = ""
					continue
				}
				offset = next
			}
			if cut.cuts == 0 {
				t.Fatal("nothing was cut")
			}
			got, err := os.ReadFile(filepath.Join(f.files, "My files/big.bin"))
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("the file differs after %d cuts: %v", cut.cuts, err)
			}
		})
	}
}

func TestNodeUploadStagingIsOutsideTheCLIsWorkingDirectory(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(900, 20)
	st := f.start(t, "a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data[:400]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.partial(), st.ID+".part")); err != nil {
		t.Fatal(err)
	}
	_ = filepath.WalkDir(f.conv, func(p string, d os.DirEntry, err error) error {
		if err == nil && (strings.Contains(p, st.ID) || strings.Contains(d.Name(), ".partial")) {
			t.Errorf("the working directory shows %s", p)
		}
		return nil
	})
}

func TestNodeUploadFinishAnswersAgainForTheFileItPublishedAndOnlyForThat(t *testing.T) {
	f := newNodeFiles(t)
	data := payload(700, 21)
	st := f.start(t, "a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data); err != nil {
		t.Fatal(err)
	}
	first, err := f.finish(st.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.finish(st.ID)
	if err != nil || again != first {
		t.Fatalf("a repeated finish = %+v, %v", again, err)
	}
	target := filepath.Join(f.files, "a.bin")
	replacement := filepath.Join(f.files, "new.tmp")
	if err := os.WriteFile(replacement, []byte("someone else's"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, target); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrUploadMissing) {
		t.Fatalf("a finish after the file was replaced: %v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "someone else's" {
		t.Errorf("the other file was touched: %q", b)
	}
}

func TestNodeUploadRemovalNeverLeavesAFinishedFileBehind(t *testing.T) {
	for i := 0; i < 40; i++ {
		f := newNodeFiles(t)
		f.put(t, nil, map[string]string{"seed.md": "x"})
		data := payload(300, 22)
		st := f.start(t, "a.bin", data)
		if _, err := f.append(t, st.ID, 0, len(data), data); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var removeErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = f.finish(st.ID) }()
		go func() {
			defer wg.Done()
			_, removeErr = f.n.client.FilesRemove(context.Background(), nacct(1), conv)
		}()
		wg.Wait()
		if removeErr != nil {
			t.Fatal(removeErr)
		}
		if _, err := os.Lstat(filepath.Join(f.files, "a.bin")); err == nil {
			t.Fatalf("round %d: a removed folder still holds the file", i)
		}
		if names := partialNames(t, f.partial()); len(names) != 0 {
			t.Fatalf("round %d: staging left: %v", i, names)
		}
	}
}

func TestNodeUploadAStaleUploadCannotBeAppendedToOrFinishedWhileTheNodeStaysUp(t *testing.T) {
	var shift atomic.Int64
	base := time.Now()
	f := newLimitedNode(t, 1<<20, 1<<30, func() time.Time { return base.Add(time.Duration(shift.Load())) })
	data := payload(500, 23)
	st := f.start(t, "a.bin", data)
	if _, err := f.append(t, st.ID, 0, len(data), data[:100]); err != nil {
		t.Fatal(err)
	}
	shift.Store(int64(25 * time.Hour))
	if _, err := f.append(t, st.ID, 100, len(data), data[100:]); !errors.Is(err, cliworker.ErrUploadMissing) {
		t.Fatalf("append: %v", err)
	}
	if _, err := f.finish(st.ID); !errors.Is(err, cliworker.ErrUploadMissing) {
		t.Fatalf("finish: %v", err)
	}
}

func TestNodeUploadAnAppendThatAdvancesNothingIsNotBelieved(t *testing.T) {
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		_, _ = rec.WriteString(`{"offset":0}`)
		return rec.Result(), nil
	})
	client := cliworker.NewRemoteWith(&http.Client{Transport: rt})
	_, err := client.UploadAppend(context.Background(), nacct(1), conv, strings.Repeat("a", 32), 0, 100, payload(100, 1))
	if !errors.Is(err, cliworker.ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNodeUploadALongPathWhoseJSONIsMostlyEscapesStillStartsAndSurvivesARestart(t *testing.T) {
	f := newNodeFiles(t)
	seg := strings.Repeat("&", 100)
	path := strings.Join([]string{seg, seg, seg, seg, seg, seg, seg, seg, seg, seg[:90]}, "/")
	if len(path) > 1024 {
		t.Fatalf("path is %d", len(path))
	}
	data := payload(50, 24)
	st, err := f.n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: path, Size: 50, SHA256: shaOf(data)})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	f.h.w.Close()
	h := newNodeAt(t, f.h.state, f.h.work, nil)
	n := newNodeAPI(t, h)
	again, err := n.client.UploadStart(context.Background(), nacct(1), conv, cliworker.UploadSpec{Path: path, Size: 50, SHA256: shaOf(data)})
	if err != nil || again.ID != st.ID {
		t.Fatalf("after a restart: %+v %v", again, err)
	}
}
