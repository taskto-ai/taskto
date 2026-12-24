package knowledge

import (
	"bytes"
	"context"
	"errors"
	"path"
	"slices"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const commitsAtOnce = 200

type namingWalk struct {
	repo  *repo
	ids   []string
	seen  map[string]bool
	found map[string][]string
}

func (s *Store) WhiteboardsNaming(ctx context.Context, sp access.Space, ids []string) (map[string][]string, error) {
	w := &namingWalk{ids: ids, seen: map[string]bool{}, found: map[string][]string{}}
	for at := ""; ; {
		err := s.read(ctx, sp, func(r *repo) error {
			w.repo = r
			next, err := r.revision(ctx, at)
			at = ""
			for n := 0; err == nil && next != nil; n++ {
				if n == commitsAtOnce {
					at = next.Hash.String()
					return nil
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := w.tree(next.TreeHash, ""); err != nil {
					return err
				}
				next, err = r.parent(next)
			}
			return err
		})
		if errors.Is(err, errNoRepo) {
			return w.found, nil
		}
		if err != nil || at == "" {
			return w.found, err
		}
	}
}

func (w *namingWalk) tree(h plumbing.Hash, dir string) error {
	if w.again(dir, h) {
		return nil
	}
	tree, err := object.GetTree(w.repo.st, h)
	if err != nil {
		return err
	}
	for _, e := range tree.Entries {
		name := path.Join(dir, e.Name)
		if e.Mode == filemode.Dir {
			err = w.tree(e.Hash, name)
		} else if shapes.IsPath(name) && !w.again(name, e.Hash) {
			err = w.version(e.Hash, name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (w *namingWalk) again(name string, h plumbing.Hash) bool {
	at := h.String() + name
	defer func() { w.seen[at] = true }()
	return w.seen[at]
}

func (w *namingWalk) version(h plumbing.Hash, name string) error {
	content, err := w.repo.blobBytes(h)
	if err != nil {
		return err
	}
	for _, id := range w.ids {
		if bytes.Contains(content, []byte(id)) && !slices.Contains(w.found[id], name) {
			w.found[id] = append(w.found[id], name)
		}
	}
	return nil
}

func (r *repo) keepWhiteboard(path string, blob plumbing.Hash, movedFrom string) error {
	if r.whiteboards == nil || !shapes.IsPath(path) || blob.IsZero() {
		return nil
	}
	if !shapes.IsPath(movedFrom) {
		movedFrom = ""
	}
	content, err := r.blobBytes(blob)
	if err != nil {
		return err
	}
	return r.whiteboards.KeepImages(r.space, path, blob.String(), content, movedFrom)
}

func (r *repo) keepWhiteboards(edits []edit) error {
	for _, e := range edits {
		if err := r.keepWhiteboard(e.name, e.hash, e.from); err != nil {
			return err
		}
	}
	return nil
}

func (r *repo) forgetWhiteboards(paths []string) error {
	for _, path := range paths {
		if r.whiteboards == nil || !shapes.IsPath(path) {
			continue
		}
		head, err := r.head()
		if err != nil {
			return err
		}
		blob, err := r.blobAt(head, path)
		if err != nil {
			return err
		}
		var content []byte
		if !blob.IsZero() {
			if content, err = r.blobBytes(blob); err != nil {
				return err
			}
		}
		if err := r.whiteboards.ForgetImages(r.space, path, content); err != nil {
			return err
		}
	}
	return nil
}
