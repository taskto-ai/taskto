package pinned

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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
