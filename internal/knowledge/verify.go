package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"taskto.ai/taskto/internal/access"
)

type BlobCheck struct {
	Present    bool
	HeadBroken bool
	Blobs      int
	Bad        int
}

type LargeCheck struct {
	Present  bool
	Pointers int
	Bad      int
}

func openForVerify(dataDir string, workspace, space int64) (*repo, error) {
	return openAt(access.SpaceDir(dataDir, workspace, space))
}

func openAt(dir string) (*repo, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fi, err := root.Lstat(gitDir)
	if errors.Is(err, fs.ErrNotExist) {
		_ = root.Close()
		return nil, nil
	}
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if !fi.IsDir() {
		_ = root.Close()
		return nil, errors.New("knowledge: the repository is not a directory")
	}
	return &repo{root: root, st: filesystem.NewStorage(rootFS{root: root, prefix: gitDir}, cache.NewObjectLRU(1<<20))}, nil
}

func headTree(r *repo) (*object.Tree, error) {
	commit, err := r.head()
	if err != nil || commit == nil {
		return nil, err
	}
	return commit.Tree()
}

func CheckBlobs(ctx context.Context, dataDir string, workspace, space int64) (BlobCheck, error) {
	r, err := openForVerify(dataDir, workspace, space)
	if r == nil || err != nil {
		return BlobCheck{}, err
	}
	defer r.close()
	out := BlobCheck{Present: true}
	if _, err := headTree(r); err != nil {
		out.HeadBroken = true
	}
	err = r.st.ForEachObjectHash(func(h plumbing.Hash) error {
		isBlob, intact := r.blobIntact(h)
		if isBlob {
			out.Blobs++
		}
		if !intact {
			out.Bad++
		}
		return ctx.Err()
	})
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		out.Bad++
	}
	if packs, packErr := r.st.ObjectPacks(); packErr != nil {
		out.Bad++
	} else if len(packs) > 0 && !readPackedBlobs(ctx, r) {
		out.Bad++
	}
	return out, ctx.Err()
}

func (r *repo) blobIntact(h plumbing.Hash) (isBlob, intact bool) {
	obj, err := r.st.EncodedObject(plumbing.AnyObject, h)
	if err != nil {
		return true, false
	}
	if obj.Type() != plumbing.BlobObject {
		return false, true
	}
	rd, err := obj.Reader()
	if err != nil {
		return true, false
	}
	defer rd.Close()
	hasher := plumbing.NewHasher(plumbing.BlobObject, obj.Size())
	if _, err := io.Copy(hasher, rd); err != nil {
		return true, false
	}
	return true, hasher.Sum() == h
}

func readPackedBlobs(ctx context.Context, r *repo) bool {
	iter, err := r.st.IterEncodedObjects(plumbing.BlobObject)
	if err != nil {
		return false
	}
	defer iter.Close()
	err = iter.ForEach(func(obj plumbing.EncodedObject) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rd, err := obj.Reader()
		if err != nil {
			return err
		}
		defer rd.Close()
		_, err = io.Copy(io.Discard, rd)
		return err
	})
	return err == nil || ctx.Err() != nil
}

func CheckLargeObjects(ctx context.Context, dataDir string, workspace, space int64) (LargeCheck, error) {
	r, err := openForVerify(dataDir, workspace, space)
	if r == nil || err != nil {
		return LargeCheck{}, err
	}
	defer r.close()
	out := LargeCheck{Present: true}
	tree, err := headTree(r)
	if err != nil {
		out.Bad++
		return out, nil
	}
	if tree == nil {
		return out, nil
	}
	broken, err := r.eachPointer(ctx, tree, func(p pointer) {
		out.Pointers++
		if !r.largeObjectMatches(p) {
			out.Bad++
		}
	})
	if broken {
		out.Bad++
	}
	return out, err
}

func (r *repo) eachPointer(ctx context.Context, tree *object.Tree, fn func(pointer)) (broken bool, err error) {
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		_, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return broken, nil
		}
		if err != nil {
			return true, nil
		}
		if entry.Mode != filemode.Regular && entry.Mode != filemode.Executable {
			continue
		}
		size, err := r.st.EncodedObjectSize(entry.Hash)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			broken = true
			continue
		}
		if err != nil || size > maxPointerSize {
			continue
		}
		content, err := r.blobBytes(entry.Hash)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			broken = true
			continue
		}
		if err != nil {
			continue
		}
		if p, ok := parsePointer(content); ok {
			fn(p)
		}
	}
}

func (r *repo) largeObjectMatches(p pointer) bool {
	f, err := r.root.Open(objectPath(p.oid))
	if err != nil {
		return false
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	return err == nil && n == p.size && hex.EncodeToString(sum.Sum(nil)) == p.oid
}

var ErrCopyUnsafe = errors.New("knowledge: the copy of a repository doesn't hold what its references name")

func copyProblem(what string, err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%w: %s: %w", ErrCopyUnsafe, what, err)
}

func liveHasMain(liveDir string) (bool, error) {
	live, err := openAt(liveDir)
	if err != nil {
		return false, err
	}
	if live == nil {
		return false, fmt.Errorf("%w: the repository is gone", ErrCopyUnsafe)
	}
	defer live.close()
	_, err = live.st.Reference(branch)
	switch {
	case errors.Is(err, plumbing.ErrReferenceNotFound):
		return false, nil
	case err != nil:
		return false, copyProblem("the live head can't be read", err)
	}
	return true, nil
}

func CheckCopy(ctx context.Context, copyDir, liveDir string) error {
	c, err := openAt(copyDir)
	if err != nil {
		return err
	}
	if c == nil {
		return fmt.Errorf("%w: it has no repository", ErrCopyUnsafe)
	}
	defer c.close()
	liveMain, err := liveHasMain(liveDir)
	if err != nil {
		return err
	}
	head, err := c.head()
	switch {
	case err != nil:
		return copyProblem("its head can't be read", err)
	case head == nil && liveMain:
		return fmt.Errorf("%w: it has no main branch", ErrCopyUnsafe)
	case head == nil:
		return nil
	}
	if err := c.checkReachable(ctx); err != nil {
		return err
	}
	tree, err := head.Tree()
	if err != nil {
		return copyProblem("its head's tree is missing", err)
	}
	missing := 0
	broken, err := c.eachPointer(ctx, tree, func(p pointer) {
		if _, err := c.root.Stat(objectPath(p.oid)); err != nil {
			missing++
		}
	})
	if err != nil {
		return err
	}
	if broken || missing > 0 {
		return fmt.Errorf("%w: %d large files' bytes are missing", ErrCopyUnsafe, missing)
	}
	return nil
}

func (r *repo) referenceTips() ([]plumbing.Hash, error) {
	iter, err := r.st.IterReferences()
	if err != nil {
		return nil, copyProblem("its references can't be listed", err)
	}
	defer iter.Close()
	var tips []plumbing.Hash
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() == plumbing.HashReference {
			tips = append(tips, ref.Hash())
		}
		return nil
	})
	if err != nil {
		return nil, copyProblem("its references can't be read", err)
	}
	return tips, nil
}

func (r *repo) checkReachable(ctx context.Context) error {
	stack, err := r.referenceTips()
	if err != nil {
		return err
	}
	seen := map[plumbing.Hash]struct{}{}
	blobs := map[plumbing.Hash]struct{}{}
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		h := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		obj, err := r.st.EncodedObject(plumbing.AnyObject, h)
		if err != nil {
			return copyProblem("object "+h.String(), err)
		}
		switch obj.Type() {
		case plumbing.CommitObject:
			commit, err := object.DecodeCommit(r.st, obj)
			if err != nil {
				return copyProblem("commit "+h.String(), err)
			}
			stack = append(stack, commit.TreeHash)
			stack = append(stack, commit.ParentHashes...)
		case plumbing.TagObject:
			tag, err := object.DecodeTag(r.st, obj)
			if err != nil {
				return copyProblem("tag "+h.String(), err)
			}
			stack = append(stack, tag.Target)
		case plumbing.TreeObject:
			tree, err := object.DecodeTree(r.st, obj)
			if err != nil {
				return copyProblem("tree "+h.String(), err)
			}
			for _, e := range tree.Entries {
				switch e.Mode {
				case filemode.Submodule:
				case filemode.Dir:
					stack = append(stack, e.Hash)
				default:
					if _, ok := blobs[e.Hash]; ok {
						continue
					}
					blobs[e.Hash] = struct{}{}
					if err := r.st.HasEncodedObject(e.Hash); err != nil {
						return copyProblem("blob "+e.Hash.String(), err)
					}
				}
			}
		}
	}
	return nil
}
