package knowledge

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
)

const (
	maxRecentFiles = 50
	maxRecentWalks = 8
)

type RecentFile struct {
	SpaceID   int64       `json:"space_id"`
	SpaceName string      `json:"space_name"`
	SpaceKind access.Kind `json:"space_kind"`
	Path      string      `json:"path"`
	Time      string      `json:"time"`
}

type RecentFileList struct {
	Files []RecentFile `json:"files" apitypes:"nonnull"`
}

type keptChange struct{ path, time string }

type keptRecent struct {
	generation int64
	changes    []keptChange
	more       bool
}

func (st *spaceState) recentOf(sp access.Space) ([]keptChange, bool) {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	if st.recent == nil || st.recent.generation != sp.Generation {
		return nil, false
	}
	return st.recent.changes, true
}

func (st *spaceState) keepRecent(k *keptRecent) {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	st.recent = k
}

func (r *repo) noteRecent(edits []edit, at string) {
	byPath := slices.Clone(edits)
	slices.SortStableFunc(byPath, func(a, b edit) int { return cmp.Compare(b.name, a.name) })
	for _, e := range byPath {
		r.recent = append(r.recent, recentChange{path: e.name, time: at, hash: e.hash})
	}
}

func (st *spaceState) followRecent(r *repo) {
	if len(r.recent) == 0 {
		return
	}
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	if st.recent == nil {
		return
	}
	if st.recent.generation != r.space.Generation {
		st.recent = nil
		return
	}
	next := slices.Clone(st.recent.changes)
	for _, c := range r.recent {
		next = slices.DeleteFunc(next, func(k keptChange) bool { return k.path == c.path })
		if !c.hash.IsZero() && !IsPersonalFile(r.space, c.path) {
			next = slices.Insert(next, 0, keptChange{path: c.path, time: c.time})
		}
	}
	more := st.recent.more || len(next) > recentKept
	if more && len(next) < recentShown {
		st.recent = nil
		return
	}
	st.recent = &keptRecent{generation: st.recent.generation, changes: next[:min(len(next), recentKept)], more: more}
}

func (s *Store) fillRecent(ctx context.Context, sp access.Space) (changes []keptChange, walked bool, err error) {
	st := s.lockSpace(sp, false, false)
	defer st.mu.RUnlock()
	if err := s.admit(ctx, st, sp); err != nil {
		return nil, false, err
	}
	if changes, ok := st.recentOf(sp); ok {
		return changes, false, nil
	}
	r, err := openRepo(s.dataDir, sp, st, false)
	if err != nil {
		return nil, false, err
	}
	kept := &keptRecent{generation: sp.Generation}
	if r == nil {
		st.keepRecent(kept)
		return nil, false, nil
	}
	defer r.close()
	r.hide(WikiContext(ctx, sp))
	found, more, err := r.recentChanges(ctx, recentKept)
	if err != nil {
		return nil, true, err
	}
	kept.more = more
	for _, c := range found {
		kept.changes = append(kept.changes, keptChange{path: c.path, time: c.time})
	}
	st.keepRecent(kept)
	return kept.changes, true, nil
}

func (s *Store) WarmRecent(ctx context.Context, list func(context.Context) ([]access.Space, error)) error {
	spaces, err := list(ctx)
	if err != nil {
		return err
	}
	for _, sp := range spaces {
		if _, _, err := s.fillRecent(ctx, sp); ctx.Err() != nil {
			return ctx.Err()
		} else if ignoreRemoved(err) != nil {
			slog.Warn("knowledge: reading a space's recent files at start", "space", sp.ID, "err", err)
		}
	}
	return nil
}

func (s *Store) RecentFiles(ctx context.Context, c *access.Checker, user, workspace int64) ([]RecentFile, error) {
	spaces, err := c.Readable(ctx, user, workspace)
	if err != nil {
		return nil, err
	}
	files := []RecentFile{}
	generations := map[int64]int64{}
	walks := 0
	for _, sp := range spaces {
		if sp.ArchivedAt != nil {
			continue
		}
		changes, ok := s.state(sp.ID).recentOf(sp)
		if !ok {
			if walks == maxRecentWalks {
				continue
			}
			var walked bool
			changes, walked, err = s.fillRecent(ctx, sp)
			if walked {
				walks++
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if ignoreRemoved(err) != nil {
				slog.Warn("knowledge: reading a space's recent files", "space", sp.ID, "err", err)
			}
		}
		if len(changes) > 0 {
			generations[sp.ID] = sp.Generation
		}
		for _, change := range changes {
			files = append(files, RecentFile{SpaceID: sp.ID, Path: change.path, Time: change.time})
		}
	}
	if s.beforeRecentCheck != nil {
		s.beforeRecentCheck()
	}
	return s.readableRecent(ctx, c, user, workspace, generations, files)
}

func (s *Store) readableRecent(ctx context.Context, c *access.Checker, user, workspace int64, generations map[int64]int64, files []RecentFile) ([]RecentFile, error) {
	ids := make([]int64, 0, len(generations))
	for id := range generations {
		ids = append(ids, id)
	}
	current, err := c.ReadableAmong(ctx, user, workspace, ids)
	if err != nil {
		return nil, err
	}
	readable := make(map[int64]access.Space, len(current))
	for _, sp := range current {
		if sp.ArchivedAt == nil && sp.Generation == generations[sp.ID] {
			readable[sp.ID] = sp
		}
	}
	files = slices.DeleteFunc(files, func(f RecentFile) bool {
		_, ok := readable[f.SpaceID]
		return !ok
	})
	slices.SortStableFunc(files, func(a, b RecentFile) int { return cmp.Compare(b.Time, a.Time) })
	files = files[:min(len(files), maxRecentFiles)]
	for i := range files {
		files[i].SpaceName, files[i].SpaceKind = readable[files[i].SpaceID].Name, readable[files[i].SpaceID].Kind
	}
	return files, nil
}

func (s *Store) handleRecentFiles(w http.ResponseWriter, r *http.Request, c *access.Checker) {
	user, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	files, err := s.RecentFiles(r.Context(), c, user.ID, m.WorkspaceID)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, RecentFileList{Files: files})
}
