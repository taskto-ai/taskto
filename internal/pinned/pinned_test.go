package pinned

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

func serve(t *testing.T, body []byte) File {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(body)
	return File{URL: srv.URL, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
}

func archive(t *testing.T, members ...string) File {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "runtime.tar.bz2"))
	if err != nil {
		t.Fatal(err)
	}
	f := serve(t, b)
	f.Members = map[string]string{}
	for _, m := range members {
		f.Members[m] = m
	}
	return f
}

func TestAnArchiveThatLacksAWantedFileInstallsNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	err := Install(context.Background(), http.DefaultClient, root, []File{archive(t, "bin/sherpa-onnx-offline-tts", "lib/missing.so")}, nil)
	if err == nil || !strings.Contains(err.Error(), "lacks 1") {
		t.Fatalf("err = %v", err)
	}
	for _, p := range []string{root, root + ".partial"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func TestABodyOfTheWrongSizeIsRefusedAndCounted(t *testing.T) {
	f := serve(t, []byte("twelve bytes"))
	f.Dest = "voice.bin"
	f.Size--
	if err := Install(context.Background(), http.DefaultClient, filepath.Join(t.TempDir(), "root"), []File{f}, nil); err == nil {
		t.Fatal("a body longer than its pin was accepted")
	}
	f.Size += 2
	if err := Install(context.Background(), http.DefaultClient, filepath.Join(t.TempDir(), "root"), []File{f}, nil); err == nil {
		t.Fatal("a body shorter than its pin was accepted")
	}
	f.Size--
	var done atomic.Int64
	root := filepath.Join(t.TempDir(), "root")
	if err := Install(context.Background(), http.DefaultClient, root, []File{f}, &done); err != nil || done.Load() != f.Size || !Ready(root, []File{f}) {
		t.Fatalf("err = %v, done = %d", err, done.Load())
	}
}

func TestTheFingerprintFollowsTheLayoutAsWellAsTheBytes(t *testing.T) {
	a := File{SHA256: "aa", Size: 1, Dest: "x"}
	b := File{SHA256: "aa", Size: 1, Dest: "y"}
	c := File{SHA256: "aa", Size: 1, Members: map[string]string{"x": "m"}}
	if Fingerprint([]File{a}) == Fingerprint([]File{b}) || Fingerprint([]File{a}) == Fingerprint([]File{c}) {
		t.Fatal("two layouts of the same bytes share a fingerprint")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ReadyFile), []byte(Fingerprint([]File{a})+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Ready(root, []File{a}) {
		t.Fatal("a marker without its file reads as ready")
	}
	if Ready(root, []File{b}) {
		t.Fatal("a marker of another layout reads as ready")
	}
}

func TestAFileWithTheRightSizeAndOtherBytesIsRefused(t *testing.T) {
	f := serve(t, []byte("the real bytes"))
	other := sha256.Sum256([]byte("other bytes!!!"))
	f.SHA256 = hex.EncodeToString(other[:])
	f.Dest = "voice.bin"
	root := filepath.Join(t.TempDir(), "root")
	err := Install(context.Background(), http.DefaultClient, root, []File{f}, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("a mismatching file was installed: %v", err)
	}
}

func TestADownloadStopsReadingAtItsPinnedSize(t *testing.T) {
	var written atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 32<<10)
		for range 2048 {
			n, err := w.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	f := File{URL: srv.URL, SHA256: strings.Repeat("0", 64), Size: 1000, Dest: "voice.bin"}
	if err := Install(context.Background(), http.DefaultClient, filepath.Join(t.TempDir(), "root"), []File{f}, nil); err == nil {
		t.Fatal("an endless body was accepted")
	}
	if got := written.Load(); got > 16<<20 {
		t.Fatalf("the server wrote %d bytes before the download stopped", got)
	}
}

func installed(t *testing.T) (string, []File) {
	t.Helper()
	files := []File{archive(t, "bin/sherpa-onnx-offline-tts", "lib/libonnxruntime.so"), serve(t, []byte("the voice")), serve(t, []byte("the other voice"))}
	files[1].Dest, files[2].Dest = "voice.bin", "other.bin"
	root := filepath.Join(t.TempDir(), "root")
	if err := Install(context.Background(), http.DefaultClient, root, files, nil); err != nil {
		t.Fatal(err)
	}
	return root, files
}

func TestAnInstalledFileThatChangedIsNoLongerReady(t *testing.T) {
	root, files := installed(t)
	voice := filepath.Join(root, "voice.bin")
	fi, err := os.Stat(voice)
	if err != nil {
		t.Fatal(err)
	}
	checker := new(Checker)
	if !checker.Ready(root, files) || !Ready(root, files) {
		t.Fatal("a fresh install is not ready")
	}
	same := []byte("THE VOICE")
	if err := os.WriteFile(voice, same, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(voice, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !checker.Ready(root, files) {
		t.Fatal("a file with its size and time as they were was hashed again")
	}
	if Ready(root, files) || new(Checker).Ready(root, files) {
		t.Fatal("a process start did not hash the installed file")
	}
	later := fi.ModTime().Add(time.Hour)
	if err := os.Chtimes(voice, later, later); err != nil {
		t.Fatal(err)
	}
	if checker.Ready(root, files) {
		t.Fatal("a file with other bytes and a new time reads as ready")
	}
	if err := os.WriteFile(voice, []byte("shorter"), 0o600); err != nil {
		t.Fatal(err)
	}
	if checker.Ready(root, files) {
		t.Fatal("a file of another size reads as ready")
	}
	if err := os.Remove(voice); err != nil || checker.Ready(root, files) {
		t.Fatalf("a missing file reads as ready: %v", err)
	}
}

type crash struct{ steps []string }

func (c *crash) arm(t *testing.T, root string, files []File, failAt int, previous bool) {
	t.Helper()
	markerWritten, retired := false, false
	count := 0
	step := func(name string) error {
		count++
		c.steps = append(c.steps, name)
		if got := Ready(root+".partial", files); got != markerWritten {
			t.Errorf("step %d (%s): the layout being built is ready = %v with the marker written = %v", count, name, got, markerWritten)
		}
		if got := Ready(root, files); got != (previous && !retired) {
			t.Errorf("step %d (%s): the live install is ready = %v, want %v", count, name, got, previous && !retired)
		}
		if count == failAt {
			return errors.New("injected")
		}
		return nil
	}
	rename = func(from, to string) error {
		if err := step("rename " + filepath.Base(to)); err != nil {
			return err
		}
		retired = retired || (previous && to == root+".old")
		return os.Rename(from, to)
	}
	writeFile = func(name string, b []byte, perm os.FileMode) error {
		if err := step("write " + filepath.Base(name)); err != nil {
			return err
		}
		markerWritten = true
		return os.WriteFile(name, b, perm)
	}
}

func disarm() { rename, writeFile = os.Rename, os.WriteFile }

func TestNoIncompleteInstallEverReadsAsReady(t *testing.T) {
	for _, previous := range []bool{false, true} {
		root, files := installed(t)
		if !previous {
			if err := os.RemoveAll(root); err != nil {
				t.Fatal(err)
			}
		}
		var dry crash
		dry.arm(t, root, files, 0, previous)
		err := Install(context.Background(), http.DefaultClient, root, files, nil)
		disarm()
		if err != nil || !Ready(root, files) {
			t.Fatalf("previous %v: err = %v, ready = %v", previous, err, Ready(root, files))
		}
		if len(dry.steps) < 6 || !strings.HasPrefix(dry.steps[len(dry.steps)-3], "write ") {
			t.Fatalf("steps = %v", dry.steps)
		}
		for failAt := 1; failAt <= len(dry.steps); failAt++ {
			if !previous {
				if err := os.RemoveAll(root); err != nil {
					t.Fatal(err)
				}
			}
			var c crash
			c.arm(t, root, files, failAt, previous)
			err := Install(context.Background(), http.DefaultClient, root, files, nil)
			disarm()
			if got := Ready(root, files); got != (err == nil || previous) {
				t.Fatalf("previous %v, failing step %d (%s): err = %v, ready = %v", previous, failAt, dry.steps[failAt-1], err, got)
			}
			for _, leftover := range []string{root + ".partial", root + ".old"} {
				if _, err := os.Stat(leftover); !os.IsNotExist(err) && failAt < len(dry.steps) {
					t.Fatalf("failing step %d left %s: %v", failAt, leftover, err)
				}
			}
		}
	}
}

func redirecting(t *testing.T, to string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusFound) }))
	t.Cleanup(srv.Close)
	return srv
}

func TestARedirectToAnUnlistedHostIsRefused(t *testing.T) {
	var hits atomic.Int64
	body := []byte("the voice")
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); _, _ = w.Write(body) }))
	t.Cleanup(target.Close)
	sum := sha256.Sum256(body)
	f := File{URL: redirecting(t, strings.Replace(target.URL, "127.0.0.1", "localhost", 1)).URL, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)), Dest: "voice.bin"}
	err := Install(context.Background(), http.DefaultClient, filepath.Join(t.TempDir(), "root"), []File{f}, nil)
	if err == nil || !strings.Contains(err.Error(), "leaves the pinned hosts") || hits.Load() != 0 {
		t.Fatalf("err = %v, hits = %d", err, hits.Load())
	}
	f.Hosts = []string{"localhost"}
	if err := Install(context.Background(), http.DefaultClient, filepath.Join(t.TempDir(), "root"), []File{f}, nil); err != nil || hits.Load() != 1 {
		t.Fatalf("a listed host: err = %v, hits = %d", err, hits.Load())
	}
}

func TestTheEgressPolicyIsConsultedOnEveryConnectionOfADownload(t *testing.T) {
	body := []byte("the voice")
	sum := sha256.Sum256(body)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(target.Close)
	f := File{URL: redirecting(t, strings.Replace(target.URL, "127.0.0.1", "127.0.0.2", 1)).URL, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)), Dest: "voice.bin", Hosts: []string{"127.0.0.2", "localhost"}}
	install := func(policy string) error {
		return Install(context.Background(), Client(egress.MustParse(policy)), filepath.Join(t.TempDir(), "root"), []File{f}, nil)
	}
	if err := install("192.0.2.0/24"); egress.Refusal(err) == nil {
		t.Fatalf("the first connection was not checked: %v", err)
	}
	if err := install("127.0.0.1"); egress.Refusal(err) == nil || !strings.Contains(err.Error(), "127.0.0.2") {
		t.Fatalf("the redirect's connection was not checked: %v", err)
	}
	f.URL = redirecting(t, strings.Replace(target.URL, "127.0.0.1", "localhost", 1)).URL
	if err := install("127.0.0.1"); err != nil {
		t.Fatalf("a listed host the policy allows: %v", err)
	}
}

func Ready(root string, files []File) bool { return new(Checker).Ready(root, files) }
