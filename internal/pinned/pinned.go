package pinned

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/egress"
)

const ReadyFile = ".ready"

type File struct {
	URL     string
	SHA256  string
	Size    int64
	Dest    string
	Members map[string]string
	Hosts   []string
}

func Total(files []File) (n int64) {
	for _, f := range files {
		n += f.Size
	}
	return
}

func (f File) paths() []string {
	if f.Dest != "" {
		return []string{f.Dest}
	}
	out := make([]string, 0, len(f.Members))
	for dest := range f.Members {
		out = append(out, dest)
	}
	return out
}

func (f File) layout() string {
	parts := []string{"file:" + f.Dest}
	for dest, member := range f.Members {
		parts = append(parts, dest+"<-"+member)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

func Fingerprint(files []File) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s %d %s\n", f.SHA256, f.Size, f.layout())
	}
	return hex.EncodeToString(h.Sum(nil))
}

type Checker struct{ seen sync.Map }

func (c *Checker) Ready(root string, files []File) bool {
	b, err := os.ReadFile(filepath.Clean(filepath.Join(root, ReadyFile)))
	head, body, _ := strings.Cut(string(b), "\n")
	if err != nil || head != Fingerprint(files) {
		return false
	}
	want := 0
	for _, f := range files {
		want += len(f.paths())
	}
	for line := range strings.Lines(body) {
		var sha, p string
		var size int64
		if _, err := fmt.Sscan(line, &sha, &size, &p); err != nil || !c.holds(filepath.Join(root, filepath.FromSlash(p)), sha, size) {
			return false
		}
		want--
	}
	return want == 0
}

func (c *Checker) holds(path, sha string, size int64) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != size {
		return false
	}
	stamp := fmt.Sprint(size, fi.ModTime().UnixNano())
	if seen, _ := c.seen.Load(path); seen != stamp {
		if got, n, err := sum(path); err != nil || got != sha || n != size {
			return false
		}
		c.seen.Store(path, stamp)
	}
	return true
}

func sum(path string) (string, int64, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func writeMarker(root string, files []File) error {
	var b strings.Builder
	b.WriteString(Fingerprint(files) + "\n")
	for _, f := range files {
		for _, p := range f.paths() {
			sha, n, err := sum(filepath.Join(root, filepath.FromSlash(p)))
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s %d %s\n", sha, n, p)
		}
	}
	return writeFile(filepath.Join(root, ReadyFile), []byte(b.String()), 0o600)
}

func Client(policy egress.Policy) *http.Client {
	t := policy.Transport(nil)
	t.ResponseHeaderTimeout = time.Minute
	return &http.Client{Transport: t}
}

var rename, writeFile = os.Rename, os.WriteFile

func Install(ctx context.Context, client *http.Client, root string, files []File, done *atomic.Int64) error {
	partial, old := root+".partial", root+".old"
	defer os.RemoveAll(partial)
	if !new(Checker).Ready(partial, files) {
		if err := stage(ctx, client, partial, files, done); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	hadRoot := rename(root, old) == nil
	if err := rename(partial, root); err != nil {
		if hadRoot {
			_ = rename(old, root)
		}
		return err
	}
	return os.RemoveAll(old)
}

func stage(ctx context.Context, client *http.Client, partial string, files []File, done *atomic.Int64) error {
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.MkdirAll(partial, 0o700); err != nil {
		return err
	}
	for _, f := range files {
		if err := fetch(ctx, client, f, partial, done); err != nil {
			return err
		}
	}
	return writeMarker(partial, files)
}

func fetch(ctx context.Context, client *http.Client, f File, dst string, done *atomic.Int64) error {
	tmp, err := os.CreateTemp(dst, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	allowed := append([]string{req.URL.Hostname()}, f.Hosts...)
	bound := *client
	bound.CheckRedirect = func(next *http.Request, _ []*http.Request) error {
		if !slices.Contains(allowed, next.URL.Hostname()) {
			return fmt.Errorf("a redirect to %s leaves the pinned hosts", next.URL.Hostname())
		}
		return nil
	}
	resp, err := bound.Do(req)
	if err != nil {
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", f.URL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", f.URL, resp.Status)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h, counter{done}), io.LimitReader(resp.Body, f.Size+1))
	if err != nil {
		return fmt.Errorf("%s: %w", f.URL, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); n != f.Size || got != f.SHA256 {
		return fmt.Errorf("%s: got %d bytes with sha256 %s, want %d bytes with sha256 %s", f.URL, n, got, f.Size, f.SHA256)
	}
	if f.Members != nil {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return extract(tmp, f.Members, dst)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return place(tmp.Name(), filepath.Join(dst, filepath.FromSlash(f.Dest)), f.Dest)
}

type counter struct{ n *atomic.Int64 }

func (c counter) Write(b []byte) (int, error) {
	if c.n != nil {
		c.n.Add(int64(len(b)))
	}
	return len(b), nil
}

func place(from, to, dest string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if strings.HasPrefix(dest, "bin/") {
		mode = 0o700
	}
	if err := os.Chmod(from, mode); err != nil {
		return err
	}
	return rename(from, to)
}

func extract(r io.Reader, members map[string]string, dst string) error {
	want := map[string]string{}
	for dest, member := range members {
		want[member] = dest
	}
	tr := tar.NewReader(bzip2.NewReader(r))
	for len(want) > 0 {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		_, inner, ok := strings.Cut(path.Clean(hdr.Name), "/")
		dest, wanted := want[inner]
		if !ok || !wanted || hdr.Typeflag != tar.TypeReg {
			continue
		}
		tmp, err := os.CreateTemp(dst, ".extract-*")
		if err != nil {
			return err
		}
		_, err = io.Copy(tmp, io.LimitReader(tr, hdr.Size))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = place(tmp.Name(), filepath.Join(dst, filepath.FromSlash(dest)), dest)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
			return err
		}
		delete(want, inner)
	}
	if len(want) > 0 {
		return fmt.Errorf("the archive lacks %d of its expected files", len(want))
	}
	return nil
}
