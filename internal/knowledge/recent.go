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

type RecentDocument struct {
	Entry
	Time string `json:"time"`
}

type RecentDocumentList struct {
	Docs []RecentDocument `json:"docs" apitypes:"nonnull"`
}

const (
	recentShown   = 10
	recentKept    = 30
	recentCommits = 200
)

type recentChange struct {
	path, time string
	hash       plumbing.Hash
}

func (s *Store) RecentDocuments(ctx context.Context, sp access.Space) ([]RecentDocument, error) {
	docs := []RecentDocument{}
	err := s.read(ctx, sp, func(r *repo) error {
		r.hide(ctx)
		changes, _, err := r.recentChanges(ctx, recentShown)
		if err != nil {
			return err
		}
		for _, c := range changes {
			entry, _, err := r.describe(c.path, c.hash)
			if err != nil {
				return err
			}
			docs = append(docs, RecentDocument{Entry: entry, Time: c.time})
		}
		return nil
	})
	if errors.Is(err, errNoRepo) {
		err = nil
	}
	return docs, err
}

func (r *repo) recentChanges(ctx context.Context, limit int) (found []recentChange, more bool, err error) {
	head, err := r.head()
	if err != nil || head == nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	c := head
	for n := 0; c != nil && n < recentCommits && len(found) < limit; n++ {
		parent, err := r.parent(c)
		if err != nil {
			return nil, false, err
		}
		from := plumbing.ZeroHash
		if parent != nil {
			from = parent.TreeHash
		}
		var changes []Change
		if err := r.diff(ctx, from, c.TreeHash, "", &changes); err != nil {
			return nil, false, err
		}
		slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
		for _, change := range changes {
			if seen[change.Path] || r.isHidden(change.Path) {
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
				return nil, false, err
			}
			if current.Mode == filemode.Dir || current.Hash.String() != change.Version {
				continue
			}
			if len(found) == limit {
				return found, true, nil
			}
			found = append(found, recentChange{path: change.Path, time: commitEntry(c).Time, hash: current.Hash})
		}
		c = parent
	}
	return found, c != nil, nil
}
