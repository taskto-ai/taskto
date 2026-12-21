package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"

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
	root, err := os.OpenRoot(access.SpaceDir(dataDir, workspace, space))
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
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		_, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			out.Bad++
			break
		}
		if entry.Mode != filemode.Regular && entry.Mode != filemode.Executable {
			continue
		}
		size, err := r.st.EncodedObjectSize(entry.Hash)
		if err != nil || size > maxPointerSize {
			continue
		}
		content, err := r.blobBytes(entry.Hash)
		if err != nil {
			continue
		}
		p, ok := parsePointer(content)
		if !ok {
			continue
		}
		out.Pointers++
		if !r.largeObjectMatches(p) {
			out.Bad++
		}
	}
	return out, nil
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
