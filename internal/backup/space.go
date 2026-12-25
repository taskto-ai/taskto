package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"taskto.ai/taskto/internal/hostmetrics"
	"taskto.ai/taskto/internal/knowledge"
)

const (
	repositoryAttempts = 30
	refReadAttempts    = 20
	maxSmallFile       = 1 << 20
	maxPackedRefs      = 64 << 20
)

var (
	repositoryWindow   = 3 * time.Minute
	damagedPause       = 20 * time.Millisecond
	refPause           = 5 * time.Millisecond
	afterRefs          func(spaceDir string)
	duringDamagedCheck func(spaceDir string)
	beforePackedRefs   func()
	beforeLink         func(src string) error
	availableBytes     = diskAvailable
	linkFile           = os.Link
)

var spaceGit = regexp.MustCompile(`^workspaces/[0-9]+/spaces/[0-9]+/\.git$`)

var pinnedTop = map[string]bool{
	"objects": true, "refs": true, "lfs": true,
	"HEAD": true, "packed-refs": true, "taskto-rewrite": true, "taskto-rewrite.tmp": true,
}

var refText = regexp.MustCompile(`^([0-9a-f]{40}|ref: [^\n]+)\n?$`)

func inRepository(name string) bool {
	i := strings.Index(name, "/.git/")
	return i >= 0 && spaceGit.MatchString(name[:i+len("/.git")])
}

func inPinned(name string) bool {
	i := strings.Index(name, "/.git/")
	if i < 0 || !spaceGit.MatchString(name[:i+len("/.git")]) {
		return false
	}
	top, _, _ := strings.Cut(name[i+len("/.git/"):], "/")
	return pinnedTop[top]
}

var inSpace = regexp.MustCompile(`^workspaces/[0-9]+/spaces/[0-9]+/`)

var boardImage = regexp.MustCompile(`^workspaces/[0-9]+/spaces/[0-9]+/\.taskto/whiteboard-images/[0-9a-f]{32}$`)

func volatile(name string) bool {
	if !inSpace.MatchString(name) {
		return false
	}
	base := name[strings.LastIndex(name, "/")+1:]
	return boardImage.MatchString(name) || strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, ".tmp") || strings.HasPrefix(base, "tmp_") || (base == "taskto-pending" && inRepository(name))
}

type Staging struct {
	Linked      int
	Copied      int
	CopiedBytes int64
}

type staged struct {
	entries  int
	files    int
	staging  Staging
	damaged  bool
	vanished bool
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func backoff(attempt int) time.Duration {
	return time.Duration(min(attempt, 10)) * 20 * time.Millisecond
}

func copyRepository(ctx context.Context, tw *tar.Writer, tmp, dataDir, name string, d fs.DirEntry) (staged, error) {
	live := filepath.Join(dataDir, filepath.FromSlash(name))
	deadline := time.Now().Add(repositoryWindow)
	var last error
	for attempt := range repositoryAttempts {
		if attempt > 0 {
			if time.Now().After(deadline) {
				break
			}
			if err := pause(ctx, backoff(attempt)); err != nil {
				return staged{}, err
			}
		}
		if _, err := os.Lstat(live); errors.Is(err, fs.ErrNotExist) {
			return staged{vanished: true}, nil
		}
		out, err := stageAndEmit(ctx, tw, tmp, live, name, d)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, knowledge.ErrCopyUnsafe) {
			return staged{}, fmt.Errorf("back up the repository %s: %w", name, err)
		}
		last = err
	}
	return staged{}, fmt.Errorf("the repository %s kept changing while it was backed up: try again: %w", name, last)
}

func stageAndEmit(ctx context.Context, tw *tar.Writer, tmp, live, name string, d fs.DirEntry) (staged, error) {
	stage, err := os.MkdirTemp(tmp, "space-")
	if err != nil {
		return staged{}, err
	}
	defer os.RemoveAll(stage)
	p := &pinner{ctx: ctx, tmp: tmp}
	if err := p.pin(live, filepath.Join(stage, ".git")); err != nil {
		return staged{}, err
	}
	out := staged{staging: p.Staging}
	err = knowledge.CheckCopy(ctx, stage, filepath.Dir(live))
	if errors.Is(err, knowledge.ErrCopyUnsafe) {
		broken, derr := isDamaged(ctx, live)
		if derr != nil {
			return staged{}, derr
		}
		if !broken {
			return staged{}, err
		}
		out.damaged, err = true, nil
	}
	if err != nil {
		return staged{}, err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name + "/", Mode: 0o700, Typeflag: tar.TypeDir, ModTime: modTime(d)}); err != nil {
		return staged{}, err
	}
	out.entries++
	entries, files, err := emit(ctx, tw, name, filepath.Join(stage, ".git"))
	out.entries += entries
	out.files = files
	return out, err
}

func isDamaged(ctx context.Context, live string) (bool, error) {
	spaceDir := filepath.Dir(live)
	for i := range 2 {
		if i > 0 {
			if err := pause(ctx, damagedPause); err != nil {
				return false, err
			}
		}
		if _, err := os.Lstat(live); errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		before, err := readRefs(ctx, live)
		if errors.Is(err, knowledge.ErrCopyUnsafe) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if duringDamagedCheck != nil {
			duringDamagedCheck(spaceDir)
		}
		checkErr := knowledge.CheckCopy(ctx, spaceDir, spaceDir)
		after, err := readRefs(ctx, live)
		if errors.Is(err, knowledge.ErrCopyUnsafe) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !maps.EqualFunc(before, after, bytes.Equal) {
			return false, nil
		}
		if !errors.Is(checkErr, knowledge.ErrCopyUnsafe) {
			return false, checkErr
		}
	}
	return true, nil
}

type pinner struct {
	Staging
	ctx     context.Context
	tmp     string
	checked bool
}

func (p *pinner) pin(live, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	refs, err := readRefs(p.ctx, live)
	if err != nil {
		return err
	}
	if afterRefs != nil {
		afterRefs(filepath.Dir(live))
	}
	for _, sub := range []string{filepath.Join("lfs", "objects"), "objects"} {
		if err := p.pinObjects(live, sub, dst); err != nil {
			return err
		}
	}
	for rel, content := range refs {
		path := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func readCapped(p string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Clean(p))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", filepath.Base(p), limit)
	}
	return b, nil
}

func readRefs(ctx context.Context, live string) (map[string][]byte, error) {
	refs := map[string][]byte{}
	read := func(rel string, strict bool, limit int64) error {
		for range refReadAttempts {
			b, err := readCapped(filepath.Join(live, rel), limit)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !strict || refText.Match(b) {
				refs[rel] = b
				return nil
			}
			if err := pause(ctx, refPause); err != nil {
				return err
			}
		}
		return fmt.Errorf("%w: a reference is being written", knowledge.ErrCopyUnsafe)
	}
	if err := read("HEAD", true, maxSmallFile); err != nil {
		return nil, err
	}
	err := filepath.WalkDir(filepath.Join(live, "refs"), func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil || !d.Type().IsRegular() {
			return err
		}
		if n := d.Name(); strings.HasSuffix(n, ".tmp") || strings.HasSuffix(n, ".lock") {
			return nil
		}
		rel, err := filepath.Rel(live, p)
		if err != nil {
			return err
		}
		return read(rel, true, maxSmallFile)
	})
	if err != nil {
		return nil, err
	}
	if beforePackedRefs != nil {
		beforePackedRefs()
	}
	if err := read("packed-refs", false, maxPackedRefs); err != nil {
		return nil, err
	}
	return refs, nil
}

func (p *pinner) pinObjects(live, sub, dst string) error {
	src := filepath.Join(live, sub)
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := p.ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		switch {
		case rel == "info" && d.IsDir():
			return filepath.SkipDir
		case !d.Type().IsRegular() || strings.HasPrefix(d.Name(), "tmp_"):
			return nil
		}
		return p.pinFile(path, filepath.Join(dst, sub, rel))
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func vanished(src string) error {
	return fmt.Errorf("%w: %s was removed after it was listed", knowledge.ErrCopyUnsafe, filepath.Base(src))
}

func (p *pinner) pinFile(src, dst string) error {
	if beforeLink != nil {
		if err := beforeLink(src); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	err := linkFile(src, dst)
	switch {
	case err == nil:
		p.Linked++
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return vanished(src)
	case errors.Is(err, fs.ErrExist):
		return nil
	}
	return p.copyFile(src, dst)
}

func (p *pinner) copyFile(src, dst string) error {
	if err := p.reserve(src); err != nil {
		return err
	}
	in, err := os.Open(filepath.Clean(src))
	if errors.Is(err, fs.ErrNotExist) {
		return vanished(src)
	}
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Clean(dst), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		_ = out.Close()
		return err
	}
	p.Copied++
	p.CopiedBytes += n
	return out.Close()
}

func (p *pinner) reserve(src string) error {
	if p.checked {
		return nil
	}
	p.checked = true
	need, err := objectBytes(p.ctx, repositoryRoot(src))
	if free, ok := availableBytes(p.ctx, p.tmp); err == nil && ok && need > free {
		return fmt.Errorf("not enough free space in the data directory to stage a copy of a repository: it needs %d bytes and %d are available (hard links aren't possible here)", need, free)
	}
	return nil
}

func repositoryRoot(src string) string {
	for dir := filepath.Dir(src); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == ".git" {
			return dir
		}
	}
	return filepath.Dir(src)
}

func objectBytes(ctx context.Context, gitDir string) (int64, error) {
	var total int64
	for _, sub := range []string{filepath.Join("lfs", "objects"), "objects"} {
		err := filepath.WalkDir(filepath.Join(gitDir, sub), func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil || !d.Type().IsRegular() {
				return err
			}
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func diskAvailable(ctx context.Context, dir string) (int64, bool) {
	d, err := hostmetrics.New(hostmetrics.Options{Dir: dir}).Disk(ctx)
	if err != nil || !d.HasAvailable {
		return 0, false
	}
	if d.AvailableBytes > math.MaxInt64 {
		return math.MaxInt64, true
	}
	return int64(d.AvailableBytes), true
}

func emit(ctx context.Context, tw *tar.Writer, name, stage string) (entries, files int, err error) {
	err = filepath.WalkDir(stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, p)
		if err != nil || rel == "." {
			return err
		}
		entry := name + "/" + filepath.ToSlash(rel)
		entries++
		if d.IsDir() {
			return tw.WriteHeader(&tar.Header{Name: entry + "/", Mode: 0o700, Typeflag: tar.TypeDir, ModTime: modTime(d)})
		}
		files++
		return addFile(tw, entry, p, d)
	})
	return entries, files, err
}

func addLive(tw *tar.Writer, name, src string, d fs.DirEntry) error {
	if info, err := d.Info(); err == nil && info.Size() > maxSmallFile {
		return addFile(tw, name, src, d)
	}
	b, err := readCapped(src, maxSmallFile)
	if err != nil {
		return err
	}
	var perm fs.FileMode
	if info, err := d.Info(); err == nil {
		perm = info.Mode().Perm()
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: int64(fileMode(perm)), Size: int64(len(b)), ModTime: modTime(d), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err = tw.Write(b)
	return err
}
