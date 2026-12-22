package knowledge

import (
	"context"

	"github.com/go-git/go-git/v5/plumbing/filemode"

	"taskto.ai/taskto/internal/access"
)

func (s *Store) SkillText(ctx context.Context, sp access.Space, name string, limit int64) ([]byte, error) {
	if err := checkPath(name); err != nil {
		return nil, ErrNotFound
	}
	var data []byte
	err := s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		head, err := r.revision(ctx, "")
		if err != nil {
			return err
		}
		e, err := r.entryAt(head, name)
		if err != nil {
			return err
		}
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
	})
	return data, err
}
