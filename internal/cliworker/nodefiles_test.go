//go:build unix

package cliworker_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type nodeFiles struct {
	h     *nodeHarness
	n     *nodeAPI
	conv  string
	files string
}

func newNodeFiles(t *testing.T) *nodeFiles {
	t.Helper()
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	conversation := filepath.Join(realPath(t, h.work), h.pairing(t), "c7")
	return &nodeFiles{h: h, n: n, conv: conversation, files: filepath.Join(conversation, "files")}
}

func (f *nodeFiles) put(t *testing.T, remove []string, files map[string]string) cliworker.PutResult {
	t.Helper()
	res, err := f.n.client.FilesPut(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), remove, tarOf(t, files))
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	return res
}

func (f *nodeFiles) collect(t *testing.T, manifest []cliworker.FileState) collected {
	t.Helper()
	var buf bytes.Buffer
	if err := f.n.client.FilesCollect(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), manifest, &buf); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var out collected
	var err error
	out.files, out.report, err = readCollected(&buf)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNodeFilesRoundTripInTheConversationsFolderAndSavesChanges(t *testing.T) {
	f := newNodeFiles(t)
	res := f.put(t, nil, map[string]string{"My files/a.md": "alpha", "My files/dir/b.md": "beta"})
	if len(res.Written) != 2 {
		t.Fatalf("written = %+v", res.Written)
	}
	for _, p := range []string{"My files/a.md", "My files/dir/b.md"} {
		fi, err := os.Stat(filepath.Join(f.files, p))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", p, fi, err)
		}
	}
	if fi, _ := os.Stat(f.files); fi.Mode().Perm() != 0o700 {
		t.Fatalf("the folder's mode is %v", fi.Mode().Perm())
	}
	if got := f.collect(t, manifestOf(res, true)); len(got.files) != 0 || len(got.report.Gone) != 0 || len(got.report.Skipped) != 0 {
		t.Fatalf("collected with no change: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(f.files, "My files/a.md"), []byte("alpha, edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.files, "My files/new.md"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.files, "My files/dir/b.md")); err != nil {
		t.Fatal(err)
	}
	got := f.collect(t, manifestOf(res, true))
	if got.files["My files/a.md"] != "alpha, edited" || got.files["My files/new.md"] != "new" || len(got.files) != 2 {
		t.Errorf("files = %v", got.files)
	}
	if len(got.report.Gone) != 1 || got.report.Gone[0] != "My files/dir/b.md" {
		t.Errorf("gone = %v", got.report.Gone)
	}
}

func TestNodeFilesCollectNeverFollowsOrTakesWhatIsNotTheFolders(t *testing.T) {
	f := newNodeFiles(t)
	res := f.put(t, nil, map[string]string{"a.md": "alpha"})
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("login"), 0o600); err != nil {
		t.Fatal(err)
	}
	login := filepath.Join(f.h.state, "login.json")
	if err := os.WriteFile(login, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.files, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(login, filepath.Join(f.files, "hard.json")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.files, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := f.collect(t, manifestOf(res, true))
	if len(got.files) != 0 {
		t.Fatalf("took %v", got.files)
	}
	reasons := map[string]cliworker.SkipReason{}
	for _, s := range got.report.Skipped {
		reasons[s.Path] = s.Reason
	}
	want := map[string]cliworker.SkipReason{"link": cliworker.SkipLink, "hard.json": cliworker.SkipHardLinked, "pipe": cliworker.SkipNotRegular}
	for p, r := range want {
		if reasons[p] != r {
			t.Errorf("%s skipped as %q, want %q (%v)", p, reasons[p], r, reasons)
		}
	}
}

func TestNodeFilesPutNeverFollowsAPlantedLinkOrWritesOutside(t *testing.T) {
	f := newNodeFiles(t)
	f.put(t, nil, map[string]string{"seed.md": "x"})
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(victim, filepath.Join(f.files, "x.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.files, "d")); err != nil {
		t.Fatal(err)
	}
	f.put(t, nil, map[string]string{"x.txt": "new", "d/in.md": "inside"})
	if b, _ := os.ReadFile(victim); string(b) != "mine" {
		t.Errorf("the link's target was written: %q", b)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("a file was written outside the folder: %v", entries)
	}
	for name, entries := range map[string][]tarEntry{
		"parent":   {{name: "f/../escape.md", body: "x"}},
		"git":      {{name: "f/.git/config", body: "x"}},
		"a link":   {{name: "f/link", typ: tar.TypeSymlink, body: "/etc/passwd"}},
		"hardlink": {{name: "f/link", typ: tar.TypeLink, body: "seed.md"}},
	} {
		_, err := f.n.client.FilesPut(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), nil, buildTar(t, entries...))
		if !errors.Is(err, cliworker.ErrFilesInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for _, p := range []string{filepath.Join(f.files, ".git"), filepath.Join(f.conv, "escape.md")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s exists", p)
		}
	}
}

func TestNodeFilesCollectRefusesAFolderThatIsAnotherPlaceOrMissing(t *testing.T) {
	f := newNodeFiles(t)
	var sink bytes.Buffer
	if err := f.n.client.FilesCollect(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), nil, &sink); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("an unbound node: %v", err)
	}
	f.put(t, nil, map[string]string{"a.md": "x"})
	outside := t.TempDir()
	if err := os.RemoveAll(f.files); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.files); err != nil {
		t.Fatal(err)
	}
	if err := f.n.client.FilesCollect(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), nil, &sink); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("a link in place of the folder: %v", err)
	}
}

func TestNodeFilesRemoveTakesTheFolderAndKeepsTheConversationsOwnFiles(t *testing.T) {
	f := newNodeFiles(t)
	if removed, err := f.n.client.FilesRemove(context.Background(), nacct(1), conv); err != nil || removed {
		t.Fatalf("remove on a node with no folder: %v %v", removed, err)
	}
	f.put(t, nil, map[string]string{"a/b.md": "x"})
	notes := filepath.Join(f.conv, "CLAUDE.md")
	if err := os.WriteFile(notes, []byte("notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.files, "a"), 0o500); err != nil {
		t.Fatal(err)
	}
	removed, err := f.n.client.FilesRemove(context.Background(), nacct(1), conv)
	if err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if _, err := os.Lstat(f.files); err == nil {
		t.Error("the folder is still there")
	}
	if _, err := os.Stat(notes); err != nil {
		t.Errorf("the conversation's own file went with it: %v", err)
	}
}

func TestNodeFilesAreOnlyForTheNodesOwnPerson(t *testing.T) {
	f := newNodeFiles(t)
	f.put(t, nil, map[string]string{"mine.md": "mine"})
	lim := cliworker.DefaultFileLimits()
	other, impostor := nacct(2), cliowner.Account{User: 1, Identity: cliworker.IdentityForTest(2)}
	for name, a := range map[string]cliowner.Account{"another person": other, "my number, their identity": impostor} {
		if _, err := f.n.client.FilesPut(context.Background(), a, conv, lim, nil, tarOf(t, map[string]string{"theirs.md": "x"})); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%s: put: %v", name, err)
		}
		if err := f.n.client.FilesCollect(context.Background(), a, conv, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%s: collect: %v", name, err)
		}
		if _, err := f.n.client.FilesRemove(context.Background(), a, conv); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%s: remove: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.files, "theirs.md")); err == nil {
		t.Error("another person's file was written")
	}
	if _, err := os.Stat(filepath.Join(f.files, "mine.md")); err != nil {
		t.Errorf("my file went: %v", err)
	}
	for _, rt := range []struct{ method, path, query string }{
		{"POST", "/files/1/7/put", "user=1"},
		{"POST", "/files/1/7/collect", "x=1"},
		{"DELETE", "/files/1/7", "user=1"},
	} {
		rec := f.n.do(rt.method, rt.path, rt.query, strings.NewReader("{}\n"), nacct(1).Identity)
		if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid" {
			t.Errorf("%s %s?%s: %d %s", rt.method, rt.path, rt.query, rec.Code, rec.Body.String())
		}
	}
	for _, rt := range []struct{ method, path string }{
		{"POST", "/files/1/0/put"}, {"POST", "/files/1/-1/collect"}, {"DELETE", "/files/1/07"}, {"POST", "/files/01/7/put"}, {"DELETE", "/files/1/7/x"},
	} {
		if rec := f.n.do(rt.method, rt.path, "", strings.NewReader("{}\n"), nacct(1).Identity); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", rt.method, rt.path, rec.Code)
		}
	}
	for _, ids := range [][]string{nil, {nacct(1).Identity, nacct(1).Identity}} {
		if rec := f.n.do("DELETE", "/files/1/7", "", nil, ids...); rec.Code != http.StatusBadRequest {
			t.Errorf("identities %v: %d", ids, rec.Code)
		}
	}
}

func TestNodeFilesOfAnotherPersonNeverBindAnUnboundNode(t *testing.T) {
	f := newNodeFiles(t)
	lim := cliworker.DefaultFileLimits()
	for _, a := range []cliowner.Account{nacct(2), {User: 1, Identity: cliworker.IdentityForTest(2)}} {
		if _, err := f.n.client.FilesPut(context.Background(), a, conv, lim, nil, tarOf(t, map[string]string{"theirs.md": "x"})); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("put: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.h.state, "identity")); err == nil {
		t.Fatal("another person's put bound the node")
	}
	if _, err := os.Stat(f.conv); err == nil {
		t.Fatal("a folder was made for another person")
	}
}

func TestNodeFilesWaitWhileATurnOfTheConversationRuns(t *testing.T) {
	f := newNodeFiles(t)
	a := startWaiting(t, f.n)
	lim := cliworker.DefaultFileLimits()
	if _, err := f.n.client.FilesPut(context.Background(), a, conv, lim, nil, tarOf(t, map[string]string{"a.md": "x"})); !errors.Is(err, cliworker.ErrBusy) {
		t.Errorf("put: %v", err)
	}
	if err := f.n.client.FilesCollect(context.Background(), a, conv, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrBusy) {
		t.Errorf("collect: %v", err)
	}
	if _, err := f.n.client.FilesRemove(context.Background(), a, conv); !errors.Is(err, cliworker.ErrBusy) {
		t.Errorf("remove: %v", err)
	}
	if _, err := f.n.client.FilesPut(context.Background(), a, conv+1, lim, nil, tarOf(t, map[string]string{"a.md": "x"})); err != nil {
		t.Errorf("another conversation: %v", err)
	}
}

func TestNodeFilesFirstPutBindsThePairedPerson(t *testing.T) {
	f := newNodeFiles(t)
	if _, err := os.Stat(filepath.Join(f.h.state, "identity")); err == nil {
		t.Fatal("bound before any call")
	}
	if _, err := f.n.client.FilesRemove(context.Background(), nacct(1), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.h.state, "identity")); err == nil {
		t.Fatal("a remove bound the node")
	}
	f.put(t, nil, map[string]string{"a.md": "x"})
	if _, err := os.Stat(filepath.Join(f.h.state, "identity")); err != nil {
		t.Fatalf("a put did not bind the node: %v", err)
	}
}

type fakeNode struct {
	remote *cliworker.Remote
}

func newFakeNode(t *testing.T, handler http.HandlerFunc) *fakeNode {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &fakeNode{remote: cliworker.NewRemoteWith(&http.Client{Transport: tr})}
}

func TestStrictClientRefusesAHostileNodesPutReply(t *testing.T) {
	good := strings.Repeat("a", 64)
	for name, body := range map[string]string{
		"a path outside":   `{"written":[{"path":"../x","size":1,"sha256":"` + good + `"}]}`,
		"a path twice":     `{"written":[{"path":"a","size":1,"sha256":"` + good + `"},{"path":"a","size":1,"sha256":"` + good + `"}]}`,
		"a negative size":  `{"written":[{"path":"a","size":-1,"sha256":"` + good + `"}]}`,
		"a huge size":      `{"written":[{"path":"a","size":9999999999999,"sha256":"` + good + `"}]}`,
		"a bad digest":     `{"written":[{"path":"a","size":1,"sha256":"zz"}]}`,
		"an unknown field": `{"written":[],"more":1}`,
		"a repeated key":   `{"written":[],"written":[]}`,
		"data after":       `{"written":[]} {}`,
		"not json":         `nope`,
	} {
		n := newFakeNode(t, func(rw http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			rw.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(rw, body)
		})
		_, err := n.remote.FilesPut(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), nil, tarOf(t, map[string]string{"a": "x"}))
		if !errors.Is(err, cliworker.ErrBadReply) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for name, status := range map[string]int{"no content": http.StatusNoContent, "created": http.StatusCreated, "accepted": http.StatusAccepted} {
		n := newFakeNode(t, func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(status)
			if status == http.StatusAccepted {
				_, _ = io.WriteString(rw, `{"removed":true}`)
			}
		})
		if _, err := n.remote.FilesRemove(context.Background(), nacct(1), conv); !errors.Is(err, cliworker.ErrBadReply) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	n := newFakeNode(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Location", "http://elsewhere/")
		rw.WriteHeader(http.StatusFound)
	})
	if _, err := n.remote.FilesRemove(context.Background(), nacct(1), conv); !errors.Is(err, cliworker.ErrRedirect) {
		t.Errorf("a redirect: %v", err)
	}
}

func TestStrictClientMapsOnlyConsistentErrorCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"missing":      {404, `{"error":"x","code":"files_missing"}`, cliworker.ErrFilesMissing},
		"busy":         {409, `{"error":"x","code":"busy"}`, cliworker.ErrBusy},
		"wrong status": {500, `{"error":"x","code":"files_missing"}`, cliworker.ErrBadReply},
		"not a reply":  {500, `<html>`, cliworker.ErrBadReply},
		"too old":      {404, `{"error":"unknown route","code":"not_found"}`, cliworker.ErrNotFound},
	} {
		n := newFakeNode(t, func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(tc.status)
			_, _ = io.WriteString(rw, tc.body)
		})
		err := n.remote.FilesCollect(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), nil, io.Discard)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

func TestStrictClientStopsAnEndlessCollectStream(t *testing.T) {
	n := newFakeNode(t, func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		chunk := make([]byte, 1<<20)
		for range 64 {
			if _, err := rw.Write(chunk); err != nil {
				return
			}
		}
	})
	lim := cliworker.FileLimits{Files: 1, Bytes: 1 << 10, File: 1 << 10, Seconds: 30}
	var sink countingWriter
	err := n.remote.FilesCollect(context.Background(), nacct(1), conv, lim, nil, &sink)
	if !errors.Is(err, cliworker.ErrFilesLimit) {
		t.Fatalf("err = %v", err)
	}
	if sink.n > 40<<20 {
		t.Errorf("took %d bytes", sink.n)
	}
}

type countingWriter struct{ n int64 }

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func TestStrictClientTreatsACutCollectStreamAsUnreachable(t *testing.T) {
	n := newFakeNode(t, func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = rw.Write([]byte("partial"))
		rw.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	err := n.remote.FilesCollect(context.Background(), nacct(1), conv, cliworker.DefaultFileLimits(), nil, io.Discard)
	if !errors.Is(err, cliworker.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestCollectedStreamOfAHostileNodeIsRefused(t *testing.T) {
	lim := cliworker.FileLimits{Files: 2, Bytes: 100, File: 50, Seconds: 30}
	report := `{"gone":[],"skipped":[]}`
	for name, entries := range map[string][]tarEntry{
		"a parent path": {{name: "f/../x", body: "x"}, {name: "r", body: report}},
		"git":           {{name: "f/a/.git/config", body: "x"}, {name: "r", body: report}},
		"a duplicate":   {{name: "f/a", body: "x"}, {name: "f/a", body: "y"}, {name: "r", body: report}},
		"a folder":      {{name: "f/d/", typ: tar.TypeDir}, {name: "r", body: report}},
		"a link":        {{name: "f/l", typ: tar.TypeSymlink, body: "/etc/passwd"}, {name: "r", body: report}},
		"no prefix":     {{name: "a", body: "x"}, {name: "r", body: report}},
		"too many":      {{name: "f/a", body: "x"}, {name: "f/b", body: "x"}, {name: "f/c", body: "x"}, {name: "r", body: report}},
		"one too large": {{name: "f/a", body: strings.Repeat("x", 51)}, {name: "r", body: report}},
		"over the total": {
			{name: "f/a", body: strings.Repeat("x", 50)}, {name: "f/b", body: strings.Repeat("x", 50)}, {name: "f/c", body: "x"}, {name: "r", body: report},
		},
		"sent and gone":   {{name: "f/a", body: "x"}, {name: "r", body: `{"gone":["a"],"skipped":[]}`}},
		"gone twice":      {{name: "r", body: `{"gone":["a","a"],"skipped":[]}`}},
		"a bad skip":      {{name: "r", body: `{"gone":[],"skipped":[{"path":"a","reason":"because"}]}`}},
		"a bad gone path": {{name: "r", body: `{"gone":["../a"],"skipped":[]}`}},
		"no report":       {{name: "f/a", body: "x"}},
	} {
		_, err := cliworker.ReadCollected(buildTar(t, entries...), lim, func(_ cliworker.CollectedFile, r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
