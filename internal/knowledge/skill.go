package knowledge

import (
	"context"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
)

func (s *Store) SkillText(ctx context.Context, sp access.Space, name string, limit int64) ([]byte, error) {
	if err := checkPath(name); err != nil {
		return nil, ErrNotFound
	}
	var data []byte
	err := s.read(sp, func(r *repo) error {
		r.hide(ctx)
		head, err := r.revision(ctx, "")
		if err != nil {
			return err
		}
		if head == nil || r.isHidden(name) {
			return ErrNotFound
		}
		tree := head.TreeHash
		rest := name
		for {
			t, err := object.GetTree(r.st, tree)
			if err != nil {
				return err
			}
			part, tail, more := strings.Cut(rest, "/")
			e := findEntry(t.Entries, part)
			if e == nil || e.Name != part {
				return ErrNotFound
			}
			if !more {
				if e.Mode != filemode.Regular && e.Mode != filemode.Executable {
					return ErrNotFound
				}
				entry, p, err := r.describe(name, e.Hash)
				if err != nil {
					return err
				}
				if p != nil || entry.Size > limit {
					return ErrNotFound
				}
				data, err = r.blobBytes(e.Hash)
				return err
			}
			if e.Mode != filemode.Dir {
				return ErrNotFound
			}
			tree, rest = e.Hash, tail
		}
	})
	return data, err
}
