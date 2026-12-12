package pinned

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlaceMakesRuntimesRunnableAndOtherFilesPrivate(t *testing.T) {
	dir := t.TempDir()
	for dest, want := range map[string]os.FileMode{"bin/tool": 0o700, "model.bin": 0o600, "lib/x.so": 0o600} {
		from := filepath.Join(dir, "from-"+strings.ReplaceAll(dest, "/", "-"))
		if err := os.WriteFile(from, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dir, "root", filepath.FromSlash(dest))
		if err := Place(from, to, dest); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(to); err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v, %v", dest, fi, err)
		}
		if _, err := os.Stat(from); !os.IsNotExist(err) {
			t.Fatalf("%s: the source stayed: %v", dest, err)
		}
	}
}

func TestExtractTakesOnlyTheWantedRegularFiles(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "runtime.tar.bz2"))
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := Extract(bytes.NewReader(b), map[string]string{"lib/libonnxruntime.so": "lib/libonnxruntime.so"}, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "lib", "libonnxruntime.so")); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dst)
	if len(entries) != 1 {
		t.Fatalf("extracted more than asked: %v", entries)
	}
	if err := Extract(bytes.NewReader(b[:len(b)/2]), map[string]string{"bin/sherpa-onnx-offline": "bin/sherpa-onnx-offline"}, t.TempDir()); err == nil {
		t.Fatal("a truncated archive was accepted")
	}
}

func TestCappedKeepsTheFirstBytesAndSaysItCut(t *testing.T) {
	c := NewCapped(4)
	if n, err := c.Write([]byte("ab")); n != 2 || err != nil || c.Cut() {
		t.Fatalf("n=%d err=%v cut=%v", n, err, c.Cut())
	}
	if n, err := c.Write([]byte("cdef")); n != 4 || err != nil || !c.Cut() {
		t.Fatalf("n=%d err=%v cut=%v", n, err, c.Cut())
	}
	if string(c.Bytes()) != "abcd" {
		t.Fatalf("bytes = %q", c.Bytes())
	}
}
