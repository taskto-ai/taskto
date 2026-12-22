package knowledge

import (
	"context"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing/filemode"

	"taskto.ai/taskto/internal/access"
)

// CurrentEntry reads metadata for an exact current file without loading its contents.
func (s *Store) CurrentEntry(ctx context.Context, sp access.Space, name string) (Entry, error) {
	if err := checkPath(name); err != nil {
		return Entry{}, err
	}
	var entry Entry
	err := s.read(ctx, sp, func(r *repo) error {
		head, err := r.revision(ctx, "")
		if err != nil {
			return err
		}
		e, err := r.entryAt(head, name)
		if err != nil {
			return err
		}
		if e.Mode == filemode.Dir {
			return fmt.Errorf("%w: %s is a folder", ErrNotFound, name)
		}
		entry, _, err = r.describe(name, e.Hash)
		return err
	})
	return entry, err
}
