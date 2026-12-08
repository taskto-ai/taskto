package knowledge

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"

	"taskto.ai/taskto/internal/access"
)

// RecentDocument describes the latest retained change to a current document.
type RecentDocument struct {
	Entry
	Time string `json:"time"`
}

// RecentDocuments scans a bounded portion of the space's history, newest first.
// It returns only paths present at the same head, never deleted documents.
func (s *Store) RecentDocuments(ctx context.Context, sp access.Space) ([]RecentDocument, error) {
	docs := []RecentDocument{}
	err := s.read(sp, func(r *repo) error {
		head, err := r.head()
		if err != nil || head == nil {
			return err
		}
		seen := map[string]bool{}
		for c, n := head, 0; c != nil && n < 200 && len(docs) < 10; n++ {
			parent, err := r.parent(c)
			if err != nil {
				return err
			}
			from := plumbing.ZeroHash
			if parent != nil {
				from = parent.TreeHash
			}
			var changes []Change
			if err := r.diff(ctx, from, c.TreeHash, "", &changes); err != nil {
				return err
			}
			slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
			for _, change := range changes {
				if seen[change.Path] {
					continue
				}
				seen[change.Path] = true
				if change.Version == "" {
					continue
				}
				current, err := r.entryAt(head, change.Path)
				if errors.Is(err, ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if current.Mode == filemode.Dir || current.Hash.String() != change.Version {
					continue
				}
				entry, _, err := r.describe(change.Path, current.Hash)
				if err != nil {
					return err
				}
				docs = append(docs, RecentDocument{Entry: entry, Time: commitEntry(c).Time})
				if len(docs) == 10 {
					break
				}
			}
			c = parent
		}
		return nil
	})
	if errors.Is(err, errNoRepo) {
		err = nil
	}
	return docs, err
}
