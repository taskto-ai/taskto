//go:build unix

package cliworker_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func TestReadCollectedRefusesAHostileStream(t *testing.T) {
	lim := cliworker.FileLimits{Files: 2, Bytes: 10, File: 6, Seconds: 30}
	report := tarEntry{name: "r", body: `{"gone":[],"skipped":[]}`}
	for name, entries := range map[string][]tarEntry{
		"no report":     {{name: "f/a", body: "x"}},
		"empty":         {},
		"parent":        {{name: "f/../a", body: "x"}, report},
		"git":           {{name: "f/.git/x", body: "x"}, report},
		"twice":         {{name: "f/a", body: "x"}, {name: "f/a", body: "y"}, report},
		"a symlink":     {{name: "f/a", typ: tar.TypeSymlink, body: "/etc/passwd"}, report},
		"a directory":   {{name: "f/a/", typ: tar.TypeDir}, report},
		"no prefix":     {{name: "a", body: "x"}, report},
		"too many":      {{name: "f/a", body: "1"}, {name: "f/b", body: "1"}, {name: "f/c", body: "1"}, report},
		"one too large": {{name: "f/a", body: "1234567"}, report},
		"too much":      {{name: "f/a", body: "123456"}, {name: "f/b", body: "12345"}, report},
		"bad gone path": {{name: "r", body: `{"gone":["../x"],"skipped":[]}`}},
		"bad report":    {{name: "r", body: `{"extra":1}`}},
	} {
		_, err := cliworker.ReadCollected(buildTar(t, entries...), lim, func(_ cliworker.CollectedFile, r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	rep, err := cliworker.ReadCollected(buildTar(t, tarEntry{name: "f/a", body: "x"}, report), lim, func(_ cliworker.CollectedFile, r io.Reader) error {
		_, err := io.Copy(io.Discard, r)
		return err
	})
	if err != nil || len(rep.Gone) != 0 {
		t.Fatalf("a good stream: %+v %v", rep, err)
	}
}

func TestFilesOverTheWorkerSocket(t *testing.T) {
	f := newFiles(t)
	remote := serve(t, f.h)
	f.api = remote
	res := f.put(t, nil, map[string]string{"a.md": "alpha", "d/b.md": "beta"})
	if len(res.Written) != 2 || res.Written[0].SHA256 != sum("alpha") {
		t.Fatalf("written = %+v", res.Written)
	}
	if got := f.collect(t, manifestOf(res, true)); len(got.files) != 0 || len(got.report.Gone) != 0 {
		t.Fatalf("no changes: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(f.files, "a.md"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.files, "d/b.md")); err != nil {
		t.Fatal(err)
	}
	got := f.collect(t, manifestOf(res, true))
	if got.files["a.md"] != "changed" || !slices.Equal(got.report.Gone, []string{"d/b.md"}) {
		t.Fatalf("changes: %+v", got)
	}
	if _, err := f.api.FilesPut(context.Background(), acct(1), conv, cliworker.DefaultFileLimits(), nil, buildTar(t, tarEntry{name: "f/.git/x", body: "x"})); !errors.Is(err, cliworker.ErrFilesInvalid) {
		t.Fatalf("an unsafe name over the socket: %v", err)
	}
	if _, err := f.api.FilesPut(context.Background(), acct(1), conv, cliworker.FileLimits{Files: 1, Bytes: 10, File: 5, Seconds: 30}, nil, tarOf(t, map[string]string{"a": "1", "b": "2"})); !errors.Is(err, cliworker.ErrFilesLimit) {
		t.Fatalf("a limit over the socket: %v", err)
	}
	var buf bytes.Buffer
	if err := f.api.FilesCollect(context.Background(), acct(1), 99, cliworker.DefaultFileLimits(), nil, &buf); !errors.Is(err, cliworker.ErrFilesMissing) {
		t.Fatalf("no folder over the socket: %v", err)
	}
	if removed, err := f.api.FilesRemove(context.Background(), acct(1), conv); err != nil || !removed {
		t.Fatalf("remove = %v %v", removed, err)
	}
}

func TestFilesRoutesRefuseABadAccountAndConversation(t *testing.T) {
	f := newFiles(t)
	srv := httptest.NewServer(f.h.w.Handler())
	t.Cleanup(srv.Close)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/files/1/0/put"},
		{http.MethodPost, "/files/1/-1/collect"},
		{http.MethodPost, "/files/1/x/put"},
		{http.MethodDelete, "/files/1/0"},
		{http.MethodPost, "/files/1/" + strconv.Itoa(conv) + "/put"},
	} {
		req, err := http.NewRequestWithContext(context.Background(), tc.method, srv.URL+tc.path, strings.NewReader("{}\n"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Taskto-Identity", acct(1).Identity)
		req.Header.Set("X-Taskto-Boot", acct(1).Boot)
		req.Header.Set("X-Taskto-Installation", acct(1).Installation)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s %s = %d", tc.method, tc.path, res.StatusCode)
		}
	}
}

type noCalls struct{ t *testing.T }

func (n noCalls) RoundTrip(*http.Request) (*http.Response, error) {
	n.t.Error("a call was made to a paired computer")
	return nil, errors.New("no calls")
}

func TestFilesAreNotAskedOfAPairedComputer(t *testing.T) {
	r := cliworker.NewRemoteWith(&http.Client{Transport: noCalls{t}})
	ctx := context.Background()
	lim := cliworker.DefaultFileLimits()
	if _, err := r.FilesPut(ctx, acct(1), conv, lim, nil, tarOf(t, nil)); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Errorf("put: %v", err)
	}
	if err := r.FilesCollect(ctx, acct(1), conv, lim, nil, io.Discard); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Errorf("collect: %v", err)
	}
	if _, err := r.FilesRemove(ctx, acct(1), conv); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Errorf("remove: %v", err)
	}
}
