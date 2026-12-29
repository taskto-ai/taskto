//go:build unix

package cliworker_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type filesAPI interface {
	FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, tarStream io.Reader) (cliworker.PutResult, error)
	FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, manifest []cliworker.FileState, out io.Writer) error
	FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error)
}

const conv = 7

type tarEntry struct {
	name string
	body string
	typ  byte
}

func buildTar(t *testing.T, entries ...tarEntry) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o644}
		if typ == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if typ == tar.TypeSymlink || typ == tar.TypeLink {
			hdr.Linkname = e.body
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func tarOf(t *testing.T, files map[string]string) io.Reader {
	t.Helper()
	var entries []tarEntry
	for _, name := range slices.Sorted(maps.Keys(files)) {
		entries = append(entries, tarEntry{name: "f/" + name, body: files[name]})
	}
	return buildTar(t, entries...)
}

type fileSetup struct {
	h     *harness
	api   filesAPI
	user  int64
	files string
}

func newFiles(t *testing.T) *fileSetup {
	t.Helper()
	h := newHarness(t, nil)
	h.introduce(t, 1, 2)
	return &fileSetup{h: h, api: h.w, user: 1, files: filepath.Join(h.home(1).Conversation(conv), "files")}
}

func (f *fileSetup) put(t *testing.T, remove []string, files map[string]string) cliworker.PutResult {
	t.Helper()
	res, err := f.api.FilesPut(context.Background(), acct(f.user), conv, cliworker.DefaultFileLimits(), remove, tarOf(t, files))
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	return res
}

func manifestOf(res cliworker.PutResult, withTime bool) []cliworker.FileState {
	out := slices.Clone(res.Written)
	if !withTime {
		for i := range out {
			out[i].MTime = 0
		}
	}
	return out
}

type collected struct {
	files  map[string]string
	report cliworker.CollectReport
}

func (f *fileSetup) collectWith(t *testing.T, lim cliworker.FileLimits, manifest []cliworker.FileState) (collected, error) {
	t.Helper()
	var buf bytes.Buffer
	if err := f.api.FilesCollect(context.Background(), acct(f.user), conv, lim, manifest, &buf); err != nil {
		return collected{}, err
	}
	var out collected
	var err error
	out.files, out.report, err = readCollected(&buf)
	return out, err
}

func readCollected(r io.Reader) (map[string]string, cliworker.CollectReport, error) {
	files := map[string]string{}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return nil, cliworker.CollectReport{}, err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, cliworker.CollectReport{}, err
		}
		if hdr.Name == "r" {
			var report cliworker.CollectReport
			return files, report, json.Unmarshal(body, &report)
		}
		files[strings.TrimPrefix(hdr.Name, "f/")] = string(body)
	}
}

func (f *fileSetup) collect(t *testing.T, manifest []cliworker.FileState) collected {
	t.Helper()
	got, err := f.collectWith(t, cliworker.DefaultFileLimits(), manifest)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	return got
}

func skippedReasons(c collected) map[string]cliworker.SkipReason {
	out := map[string]cliworker.SkipReason{}
	for _, s := range c.report.Skipped {
		out[s.Path] = s.Reason
	}
	return out
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestFilesRoundTripWithNoChangesIsEmpty(t *testing.T) {
	f := newFiles(t)
	res := f.put(t, nil, map[string]string{"a.md": "alpha", "dir/b.md": "beta", "dir/deep/c.txt": "gamma"})
	if len(res.Written) != 3 {
		t.Fatalf("written = %+v", res.Written)
	}
	info, err := os.Stat(f.files)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the folder: %v %v", info, err)
	}
	for _, p := range []string{"a.md", "dir/b.md"} {
		fi, err := os.Stat(filepath.Join(f.files, p))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", p, fi, err)
		}
		if time.Since(fi.ModTime()) < time.Second {
			t.Errorf("%s was left with a time that a quick edit could share", p)
		}
	}
	if fi, _ := os.Stat(filepath.Join(f.files, "dir")); fi.Mode().Perm() != 0o700 {
		t.Fatalf("the subfolder's mode is %v", fi.Mode().Perm())
	}
	for _, withTime := range []bool{true, false} {
		got := f.collect(t, manifestOf(res, withTime))
		if len(got.files) != 0 || len(got.report.Gone) != 0 || len(got.report.Skipped) != 0 || got.report.Truncated {
			t.Fatalf("with times %v: collected %+v", withTime, got)
		}
	}
}

func TestFilesCollectFindsChangedAddedAndRemoved(t *testing.T) {
	f := newFiles(t)
	res := f.put(t, nil, map[string]string{"keep.md": "same", "edit.md": "before", "gone.md": "bye", "dir/gone2.md": "bye"})
	manifest := manifestOf(res, true)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(f.files, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("edit.md", "after!")
	write("new.md", "fresh")
	if err := os.MkdirAll(filepath.Join(f.files, "made"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("made/inner.md", "inner")
	for _, name := range []string{"gone.md", "dir/gone2.md"} {
		if err := os.Remove(filepath.Join(f.files, name)); err != nil {
			t.Fatal(err)
		}
	}
	got := f.collect(t, manifest)
	want := map[string]string{"edit.md": "after!", "new.md": "fresh", "made/inner.md": "inner"}
	if len(got.files) != len(want) {
		t.Fatalf("changed = %v", got.files)
	}
	for p, body := range want {
		if got.files[p] != body {
			t.Errorf("%s = %q, want %q", p, got.files[p], body)
		}
	}
	if !slices.Equal(got.report.Gone, []string{"dir/gone2.md", "gone.md"}) {
		t.Errorf("gone = %v", got.report.Gone)
	}
}

func TestFilesCollectHashesWhenTheManifestHasNoTime(t *testing.T) {
	f := newFiles(t)
	res := f.put(t, nil, map[string]string{"a.md": "12345"})
	path := filepath.Join(f.files, "a.md")
	if err := os.WriteFile(path, []byte("abcde"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := f.collect(t, manifestOf(res, false))
	if got.files["a.md"] != "abcde" {
		t.Fatalf("a same-size edit was missed: %v", got.files)
	}
}

func TestFilesPutReplacesWhatIsAtThePath(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"a/b.md": "one", "c.md": "two"})
	f.put(t, []string{"c.md"}, map[string]string{"a": "now a file", "c.md/x": "now a folder"})
	for p, want := range map[string]string{"a": "now a file", "c.md/x": "now a folder"} {
		b, err := os.ReadFile(filepath.Join(f.files, p))
		if err != nil || string(b) != want {
			t.Errorf("%s = %q %v", p, b, err)
		}
	}
	f.put(t, []string{"a", "c.md", "missing/x"}, nil)
	entries, _ := os.ReadDir(f.files)
	if len(entries) != 0 {
		t.Fatalf("left: %v", entries)
	}
}

func TestFilesPutNeverFollowsAPlantedLink(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(f.files, "x.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.files, "d")); err != nil {
		t.Fatal(err)
	}
	f.put(t, nil, map[string]string{"x.txt": "from the server", "d/y.txt": "also"})
	if b, _ := os.ReadFile(victim); string(b) != "untouched" {
		t.Fatalf("the link's target was written: %q", b)
	}
	if _, err := os.Stat(filepath.Join(outside, "y.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was made through a linked folder: %v", err)
	}
	for _, p := range []string{"x.txt", "d/y.txt"} {
		fi, err := os.Lstat(filepath.Join(f.files, p))
		if err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s: %v %v", p, fi, err)
		}
	}
	if fi, _ := os.Lstat(filepath.Join(f.files, "d")); !fi.IsDir() {
		t.Error("the planted link is still where the folder should be")
	}
}

func TestFilesPutRemovalNeverFollowsALink(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.files, "d")); err != nil {
		t.Fatal(err)
	}
	f.put(t, []string{"d/victim.txt"}, nil)
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("a removal went through a link: %v", err)
	}
}

func TestFilesCollectSkipsALinkAndNeverReadsItsTarget(t *testing.T) {
	f := newFiles(t)
	res := f.put(t, nil, map[string]string{"own.md": "mine", "linked/inner.md": "kept"})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("the login"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "more"), []byte("more"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(f.files, "secret")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(f.files, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.files, "linked")); err != nil {
		t.Fatal(err)
	}
	got := f.collect(t, manifestOf(res, true))
	if len(got.files) != 0 {
		t.Fatalf("a link's target was collected: %v", got.files)
	}
	reasons := skippedReasons(got)
	if reasons["secret"] != cliworker.SkipLink || reasons["linked"] != cliworker.SkipLink {
		t.Fatalf("skipped = %+v", got.report.Skipped)
	}
	if len(got.report.Gone) != 0 {
		t.Fatalf("files under a replaced folder were taken as gone: %v", got.report.Gone)
	}
}

func TestFilesCollectSkipsAHardLinkToAFileOutside(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"own.md": "mine"})
	outside := t.TempDir()
	login := filepath.Join(outside, "login.json")
	if err := os.WriteFile(login, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(login, filepath.Join(f.files, "login.json")); err != nil {
		t.Skipf("hard links aren't available here: %v", err)
	}
	got := f.collect(t, nil)
	if skippedReasons(got)["login.json"] != cliworker.SkipHardLinked {
		t.Fatalf("skipped = %+v", got.report.Skipped)
	}
	if _, ok := got.files["login.json"]; ok {
		t.Fatal("a hard-linked file was collected")
	}
	if got.files["own.md"] != "mine" {
		t.Fatalf("the plain file is missing: %v", got.files)
	}
}

func TestFilesCollectSkipsAPipeWithoutBlocking(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"own.md": "mine"})
	if err := syscall.Mkfifo(filepath.Join(f.files, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.files, "z-pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan collected, 1)
	go func() { done <- f.collect(t, nil) }()
	select {
	case got := <-done:
		reasons := skippedReasons(got)
		if reasons["pipe"] != cliworker.SkipNotRegular || reasons["z-pipe"] != cliworker.SkipNotRegular {
			t.Fatalf("skipped = %+v", got.report.Skipped)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the collect blocked on a pipe")
	}
}

func TestFilesPutRefusesUnsafeStreams(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	for name, entries := range map[string][]tarEntry{
		"parent":          {{name: "f/../escape.md", body: "x"}},
		"parent inside":   {{name: "f/a/../../escape.md", body: "x"}},
		"absolute":        {{name: "f//tmp/escape.md", body: "x"}},
		"git":             {{name: "f/.git/config", body: "x"}},
		"git deep":        {{name: "f/a/.GIT/hooks", body: "x"}},
		"managed":         {{name: "f/.taskto/x", body: "x"}},
		"no prefix":       {{name: "escape.md", body: "x"}},
		"backslash":       {{name: `f/a\b`, body: "x"}},
		"a folder":        {{name: "f/dir/", typ: tar.TypeDir}},
		"a symlink":       {{name: "f/link", typ: tar.TypeSymlink, body: "/etc/passwd"}},
		"a hard link":     {{name: "f/link", typ: tar.TypeLink, body: "seed.md"}},
		"after a good":    {{name: "f/ok.md", body: "x"}, {name: "f/../escape.md", body: "x"}},
		"dot":             {{name: "f/.", body: "x"}},
		"non-shortest":    {{name: "f/a//b", body: "x"}},
		"too deep":        {{name: "f/" + strings.Repeat("d/", 20) + "x", body: "x"}},
		"a long name":     {{name: "f/" + strings.Repeat("n", 300), body: "x"}},
		"not utf-8":       {{name: "f/a\xff\xfeb", body: "x"}},
		"a long path":     {{name: "f/" + strings.Repeat(strings.Repeat("p", 200)+"/", 6) + "x", body: "x"}},
		"the report name": {{name: "r", body: "x"}},
	} {
		_, err := f.api.FilesPut(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), nil, buildTar(t, entries...))
		if !errors.Is(err, cliworker.ErrFilesInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for _, remove := range [][]string{{"../escape"}, {"/abs"}, {".git"}, {"a/.git/x"}, {""}} {
		_, err := f.api.FilesPut(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), remove, tarOf(t, nil))
		if !errors.Is(err, cliworker.ErrFilesInvalid) {
			t.Errorf("removal %v: err = %v", remove, err)
		}
	}
	root := filepath.Dir(f.h.home(1).Root)
	for _, p := range []string{filepath.Join(f.files, ".git"), filepath.Join(f.files, "escape.md"), filepath.Join(f.h.home(1).Conversation(conv), "escape.md"), filepath.Join(root, "escape.md"), "/tmp/escape.md"} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s exists", p)
		}
	}
}

func TestFilesPutRefusesABadConversationAndLimits(t *testing.T) {
	f := newFiles(t)
	ctx := context.Background()
	if _, err := f.api.FilesPut(ctx, acct(1), 0, cliworker.DefaultFileLimits(), nil, tarOf(t, nil)); err == nil {
		t.Error("conversation 0 was accepted")
	}
	if _, err := f.api.FilesPut(ctx, acct(1), -3, cliworker.DefaultFileLimits(), nil, tarOf(t, nil)); err == nil {
		t.Error("a negative conversation was accepted")
	}
	for _, lim := range []cliworker.FileLimits{{}, {Files: 1, Bytes: 10, File: 20, Seconds: 1}, {Files: 1, Bytes: 10, File: 5}} {
		if _, err := f.api.FilesPut(ctx, acct(1), conv, lim, nil, tarOf(t, nil)); err == nil {
			t.Errorf("limits %+v were accepted", lim)
		}
	}
	if _, err := os.Stat(f.h.home(1).Conversation(conv)); err == nil {
		t.Error("a refused call made the conversation's folder")
	}
}

func TestFilesPutLimits(t *testing.T) {
	f := newFiles(t)
	lim := cliworker.FileLimits{Files: 2, Bytes: 12, File: 8, Seconds: 30}
	for name, files := range map[string]map[string]string{
		"count": {"a": "1", "b": "2", "c": "3"},
		"file":  {"a": "123456789"},
		"total": {"a": "12345678", "b": "12345"},
	} {
		_, err := f.api.FilesPut(context.Background(), acct(1), conv, lim, nil, tarOf(t, files))
		if !errors.Is(err, cliworker.ErrFilesLimit) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := f.api.FilesPut(context.Background(), acct(1), conv, lim, nil, tarOf(t, map[string]string{"a": "12345678", "b": "1234"})); err != nil {
		t.Fatalf("within the limits: %v", err)
	}
}

func TestFilesCollectLimits(t *testing.T) {
	f := newFiles(t)
	res := f.put(t, nil, map[string]string{"a": "1", "b": "2", "c": "3", "d": "4"})
	manifest := manifestOf(res, false)

	got, err := f.collectWith(t, cliworker.FileLimits{Files: 2, Bytes: 100, File: 100, Seconds: 30}, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !got.report.Truncated || len(got.report.Gone) != 0 || len(got.files) > 2 {
		t.Fatalf("over the count: %+v %v", got.report, got.files)
	}
	if skippedReasons(got)["c"] != cliworker.SkipOverCount {
		t.Fatalf("skipped = %+v", got.report.Skipped)
	}

	for _, name := range []string{"a", "b", "c", "d"} {
		if err := os.WriteFile(filepath.Join(f.files, name), []byte(strings.Repeat(name, 6)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err = f.collectWith(t, cliworker.FileLimits{Files: 10, Bytes: 100, File: 5, Seconds: 30}, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.files) != 0 || skippedReasons(got)["a"] != cliworker.SkipTooLarge || len(got.report.Gone) != 0 {
		t.Fatalf("over one file: %+v %v", got.report, got.files)
	}

	got, err = f.collectWith(t, cliworker.FileLimits{Files: 10, Bytes: 13, File: 6, Seconds: 30}, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.files) != 2 || skippedReasons(got)["c"] != cliworker.SkipOverTotal || skippedReasons(got)["d"] != cliworker.SkipOverTotal {
		t.Fatalf("over the total: %+v %v", got.report, got.files)
	}
	if len(got.report.Gone) != 0 {
		t.Fatalf("a file left out for its size was taken as gone: %v", got.report.Gone)
	}
}

func TestAnUnchangedFileOverTheLimitIsNotSkipped(t *testing.T) {
	f := newFiles(t)
	sent := manifestOf(f.put(t, nil, map[string]string{"big.zip": "0123456789"}), true)
	small := cliworker.FileLimits{Files: 10, Bytes: 100, File: 5, Seconds: 30}

	got, err := f.collectWith(t, small, sent)
	if err != nil || len(got.report.Skipped) != 0 || len(got.report.Gone) != 0 || len(got.files) != 0 {
		t.Fatalf("unchanged: %+v, %v", got.report, err)
	}
	if err := os.WriteFile(filepath.Join(f.files, "big.zip"), []byte("9876543210+"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = f.collectWith(t, small, sent)
	if err != nil || skippedReasons(got)["big.zip"] != cliworker.SkipTooLarge {
		t.Fatalf("changed: %+v, %v", got.report, err)
	}
}

func TestFilesCollectSkipsNamesTheKnowledgeBaseRefuses(t *testing.T) {
	f := newFiles(t)
	res := f.put(t, nil, map[string]string{"seed": "x"})
	for _, p := range []string{".git/config", ".taskto/x", "back\\slash"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(f.files, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.files, p), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := f.collect(t, manifestOf(res, true))
	if len(got.files) != 0 {
		t.Fatalf("collected %v", got.files)
	}
	reasons := skippedReasons(got)
	for _, p := range []string{".git", ".taskto", "back\\slash"} {
		if reasons[p] != cliworker.SkipBadName {
			t.Errorf("%s: %+v", p, got.report.Skipped)
		}
	}
}

func TestFilesCollectRefusesAMissingOrReplacedFolderInsteadOfSayingEverythingIsGone(t *testing.T) {
	f := newFiles(t)
	manifest := []cliworker.FileState{{Path: "a.md", Size: 1, SHA256: sum("x")}}
	var buf bytes.Buffer
	if err := f.api.FilesCollect(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), manifest, &buf); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("no folder: %v", err)
	}
	f.put(t, nil, map[string]string{"a.md": "x"})
	outside := t.TempDir()
	if err := os.RemoveAll(f.files); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.files); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := f.api.FilesCollect(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), manifest, &buf); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("a link in place of the folder: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatal("a stream was written")
	}
	if _, err := f.api.FilesPut(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"b.md": "y"})); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("a put through a link in place of the folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "b.md")); err == nil {
		t.Fatal("a file was written through the link")
	}
}

func TestFilesRemoveTakesTheFolderAndKeepsTheConversationDirectory(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"a/b.md": "x"})
	if err := os.Chmod(filepath.Join(f.files, "a"), 0o500); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(f.h.home(1).Conversation(conv), "CLAUDE.md")
	if err := os.WriteFile(notes, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := f.api.FilesRemove(context.Background(), acct(1), conv)
	if err != nil || !removed {
		t.Fatalf("remove = %v %v", removed, err)
	}
	if _, err := os.Lstat(f.files); err == nil {
		t.Fatal("the folder is still there")
	}
	if _, err := os.Stat(notes); err != nil {
		t.Fatalf("the conversation's own file went: %v", err)
	}
	if removed, err := f.api.FilesRemove(context.Background(), acct(1), conv); err != nil || removed {
		t.Fatalf("second remove = %v %v", removed, err)
	}
	if removed, err := f.api.FilesRemove(context.Background(), acct(1), 99); err != nil || removed {
		t.Fatalf("remove of another conversation = %v %v", removed, err)
	}
	unknown := cliowner.Account{User: 90, Identity: cliworker.IdentityForTest(90), Boot: cliworker.TestBoot, Installation: cliworker.TestInstallation}
	if removed, err := f.api.FilesRemove(context.Background(), unknown, conv); err != nil || removed {
		t.Fatalf("remove for an unknown account = %v %v", removed, err)
	}
}

func TestFilesRemoveTakesALinkInPlaceOfTheFolderAndNotItsTarget(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"a.md": "x"})
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.md")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.files); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.files); err != nil {
		t.Fatal(err)
	}
	if removed, err := f.api.FilesRemove(context.Background(), acct(1), conv); err != nil || !removed {
		t.Fatalf("remove = %v %v", removed, err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("the link's target was removed: %v", err)
	}
}

func TestFilesOfOneConversationAreNotAnother(t *testing.T) {
	f := newFiles(t)
	f.put(t, nil, map[string]string{"a.md": "one"})
	other := filepath.Join(f.h.home(1).Conversation(8), "files")
	if _, err := os.Stat(other); err == nil {
		t.Fatal("another conversation has a folder")
	}
	if _, err := os.Stat(filepath.Join(f.h.home(2).Conversation(conv), "files")); err == nil {
		t.Fatal("another user has a folder")
	}
}

func TestFilesRefusalsNeverCarryTheWorkersPaths(t *testing.T) {
	f := newFiles(t)
	root := f.h.layout.Root
	manifest := []cliworker.FileState{{Path: "a.md", Size: 1, SHA256: sum("x")}}
	var buf bytes.Buffer
	err := f.api.FilesCollect(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), manifest, &buf)
	if !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "/") {
		t.Fatalf("the error names a path: %v", err)
	}
	f.h.introduce(t, 3)
	if err := os.RemoveAll(f.h.home(3).Root); err != nil {
		t.Fatal(err)
	}
	err = f.api.FilesCollect(context.Background(), acct(3), conv, cliworker.DefaultFileLimits(), manifest, &buf)
	if err == nil || strings.Contains(err.Error(), root) {
		t.Fatalf("a home that isn't there: %v", err)
	}
}

type stalledReader struct{ stop chan struct{} }

func (s stalledReader) Read([]byte) (int, error) {
	<-s.stop
	return 0, io.EOF
}

func TestFilesPutPastItsTimeIsKilledAndAnswersFilesTimeout(t *testing.T) {
	f := newFiles(t)
	stalled := stalledReader{stop: make(chan struct{})}
	time.AfterFunc(1500*time.Millisecond, func() { close(stalled.stop) })
	lim := cliworker.DefaultFileLimits()
	lim.Seconds = 1
	start := time.Now()
	_, err := f.api.FilesPut(context.Background(), acct(1), conv, lim, nil, stalled)
	if !errors.Is(err, cliworker.ErrFilesTimeout) {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}
