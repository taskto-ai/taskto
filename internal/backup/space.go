package backup

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"taskto.ai/taskto/internal/knowledge"
)

const repositoryAttempts = 30

const refReadAttempts = 20

var afterRefs func(spaceDir string)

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

func copyRepository(ctx context.Context, tw *tar.Writer, tmp, dataDir, name string) (entries, files int, err error) {
	live := filepath.Join(dataDir, filepath.FromSlash(name))
	for range repositoryAttempts {
		stage, err := os.MkdirTemp(tmp, "space-")
		if err != nil {
			return 0, 0, err
		}
		err = pin(ctx, live, filepath.Join(stage, ".git"))
		if err == nil {
			err = knowledge.CheckCopy(ctx, stage, filepath.Dir(live))
		}
		if errors.Is(err, knowledge.ErrCopyUnsafe) && damaged(ctx, filepath.Dir(live)) {
			err = nil
		}
		if err == nil {
			entries, files, err = emit(ctx, tw, name, filepath.Join(stage, ".git"))
			_ = os.RemoveAll(stage)
			return entries, files, err
		}
		_ = os.RemoveAll(stage)
		if !errors.Is(err, knowledge.ErrCopyUnsafe) {
			return 0, 0, err
		}
	}
	return 0, 0, fmt.Errorf("the repository %s kept changing while it was backed up: try again", name)
}

func damaged(ctx context.Context, spaceDir string) bool {
	for range 2 {
		if !errors.Is(knowledge.CheckCopy(ctx, spaceDir, spaceDir), knowledge.ErrCopyUnsafe) {
			return false
		}
	}
	return true
}

func pin(ctx context.Context, live, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	refs, err := readRefs(ctx, live)
	if err != nil {
		return err
	}
	if afterRefs != nil {
		afterRefs(filepath.Dir(live))
	}
	for _, sub := range []string{filepath.Join("lfs", "objects"), "objects"} {
		if err := pinObjects(ctx, filepath.Join(live, sub), filepath.Join(dst, sub)); err != nil {
			return err
		}
	}
	for rel, content := range refs {
		p := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func readRefs(ctx context.Context, live string) (map[string][]byte, error) {
	refs := map[string][]byte{}
	read := func(rel string, strict bool) error {
		for range refReadAttempts {
			b, err := os.ReadFile(filepath.Clean(filepath.Join(live, rel)))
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
			time.Sleep(5 * time.Millisecond)
		}
		return fmt.Errorf("%w: a reference is being written", knowledge.ErrCopyUnsafe)
	}
	if err := read("HEAD", true); err != nil {
		return nil, err
	}
	if err := read("packed-refs", false); err != nil {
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
		rel, err := filepath.Rel(live, p)
		if err != nil {
			return err
		}
		return read(rel, true)
	})
	return refs, err
}

func pinObjects(ctx context.Context, src, dst string) error {
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		switch {
		case rel == "info" && d.IsDir():
			return filepath.SkipDir
		case !d.Type().IsRegular() || strings.HasPrefix(d.Name(), "tmp_"):
			return nil
		}
		return pinFile(p, filepath.Join(dst, rel))
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func pinFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	err := os.Link(src, dst)
	switch {
	case err == nil || errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, fs.ErrExist):
		return nil
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(filepath.Clean(src))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Clean(dst), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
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
	b, err := os.ReadFile(filepath.Clean(src))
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
