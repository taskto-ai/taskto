//go:build unix

package cliworker

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openFilesRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "files")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

func TestCollectOfAFolderThatCanNoLongerBeReadIsRefusedAndNeverSaysEverythingIsGone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	root, dir := openFilesRoot(t)
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	manifest, err := json.Marshal(map[string][]FileState{"files": {{Path: "a.md", Size: 1}, {Path: "b/c.md", Size: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = filesCollect(root, bytes.NewReader(manifest), DefaultFileLimits(), &out)
	if !errors.Is(err, ErrFilesMissing) {
		t.Fatalf("err = %v, a stream of %d bytes", err, out.Len())
	}
	if out.Len() != 0 {
		t.Fatalf("a stream was written: %q", out.String())
	}
}

func writeTar(t *testing.T, w io.Writer, files map[string]string) {
	t.Helper()
	tw := tar.NewWriter(w)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: "f/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
}

type readCounter struct {
	r     io.Reader
	reads int
}

func (c *readCounter) Read(p []byte) (int, error) {
	c.reads++
	return c.r.Read(p)
}

func TestPutReadsItsRemovalsInBlocksAndKeepsTheTarStreamIntact(t *testing.T) {
	root, dir := openFilesRoot(t)
	removals := make([]string, 20000)
	for i := range removals {
		removals[i] = strings.Repeat("d", 40) + "/" + strings.Repeat("n", 20)
	}
	line, err := json.Marshal(map[string][]string{"remove": removals})
	if err != nil {
		t.Fatal(err)
	}
	var tarBytes bytes.Buffer
	writeTar(t, &tarBytes, map[string]string{"a.md": "alpha", "b/c.md": "beta"})
	counted := &readCounter{r: io.MultiReader(bytes.NewReader(append(line, '\n')), &tarBytes)}
	var out bytes.Buffer
	if err := filesPut(root, counted, DefaultFileLimits(), &out); err != nil {
		t.Fatal(err)
	}
	if counted.reads > 100 {
		t.Fatalf("%d reads for %d bytes", counted.reads, len(line))
	}
	for name, want := range map[string]string{"a.md": "alpha", "b/c.md": "beta"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
}

func TestPutsReplyKeepsItsPathsAsTheyAre(t *testing.T) {
	root, _ := openFilesRoot(t)
	line := []byte("{\"remove\":[]}\n")
	var tarBytes bytes.Buffer
	writeTar(t, &tarBytes, map[string]string{"<a&b>.md": "x"})
	var out bytes.Buffer
	if err := filesPut(root, io.MultiReader(bytes.NewReader(line), &tarBytes), DefaultFileLimits(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"<a&b>.md"`) {
		t.Fatalf("reply = %q", out.String())
	}
}

func TestPutsReplyAlwaysFitsWhatTheCallerReads(t *testing.T) {
	worst := strings.Join([]string{
		strings.Repeat(`"`, 255), strings.Repeat(`"`, 255), strings.Repeat(`"`, 255), strings.Repeat(`"`, 255),
	}, "/")
	if err := checkFilePath(worst); err != nil {
		t.Fatalf("not the worst valid path: %v", err)
	}
	written := make([]FileState, maxLimitFiles)
	for i := range written {
		written[i] = FileState{Path: worst, Size: 1<<63 - 1, SHA256: strings.Repeat("f", 64), MTime: -1 << 62}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(PutResult{Written: written}); err != nil {
		t.Fatal(err)
	}
	if out.Len() > maxManifest {
		t.Fatalf("%d files can make a reply of %d bytes, over %d", maxLimitFiles, out.Len(), maxManifest)
	}
}
