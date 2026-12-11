package knowledge

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"taskto.ai/taskto/internal/access"
)

type usage struct {
	versioned, unversioned       int64
	versionedErr, unversionedErr error
}

func (u usage) whole() bool { return u.versionedErr == nil && u.unversionedErr == nil }

type usageCache struct {
	gen uint64
	cur *usage
}

func (st *spaceState) published() (usage, uint64, bool) {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	if st.cache.cur == nil || !st.cache.cur.whole() {
		return usage{}, st.cache.gen, false
	}
	return *st.cache.cur, st.cache.gen, true
}

func (st *spaceState) kept() (usage, bool) {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	if st.cache.cur == nil {
		return usage{}, false
	}
	return *st.cache.cur, true
}

func (st *spaceState) publish(u *usage) {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	st.cache.gen++
	st.cache.cur = u
}

func (st *spaceState) touch() {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	st.cache.gen++
}

func (st *spaceState) changes() uint64 {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	return st.cache.gen
}

func (st *spaceState) publishIfUnchanged(gen uint64, u *usage) bool {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	if st.cache.gen != gen {
		return false
	}
	st.cache.gen++
	st.cache.cur = u
	return true
}

func (st *spaceState) fill(gen uint64, u usage) usage {
	st.cacheMu.Lock()
	defer st.cacheMu.Unlock()
	if st.cache.gen == gen {
		st.cache.gen++
		st.cache.cur = &u
		return u
	}
	if st.cache.cur != nil && st.cache.cur.whole() {
		return *st.cache.cur
	}
	return u
}

func (s *Store) Usage(sp access.Space) (versioned, unversioned int64, err error) {
	st := s.state(sp.ID)
	u, gen, ok := st.published()
	if ok {
		return u.versioned, u.unversioned, nil
	}
	u, err = s.measure(context.Background(), sp)
	if err != nil {
		return 0, 0, err
	}
	if s.afterMeasure != nil {
		s.afterMeasure(sp)
	}
	u = st.fill(gen, u)
	return u.versioned, u.unversioned, nil
}

func (s *Store) Kept(sp access.Space) (versioned, unversioned int64, versionedErr, unversionedErr error, ok bool) {
	if u, kept := s.state(sp.ID).kept(); kept {
		return u.versioned, u.unversioned, u.versionedErr, u.unversionedErr, true
	}
	if _, err := os.Lstat(sp.Dir(s.dataDir)); errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil, nil, true
	}
	return 0, 0, nil, nil, false
}

func (s *Store) measure(ctx context.Context, sp access.Space) (usage, error) {
	root, err := os.OpenRoot(sp.Dir(s.dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return usage{}, nil
	}
	if err != nil {
		return usage{}, err
	}
	defer root.Close()
	if s.duringMeasure != nil {
		s.duringMeasure(sp)
	}
	var u usage
	if u.versioned, err = gitSizeContext(ctx, root.FS()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return usage{}, err
	}
	err = walkObjectsContext(ctx, root.FS(), func(_ string, size int64) { u.unversioned += size })
	return u, err
}

func (s *Store) SetQuota(check func(sp access.Space, adding int64) (release func(), err error)) {
	s.quota = check
}

func (s *Store) reserveQuota(r *repo, sp access.Space, n int64) error {
	if s.quota == nil || n <= 0 {
		return nil
	}
	s.publishUsage(r)
	release, err := s.quota(sp, n)
	if err != nil {
		return err
	}
	if release != nil {
		r.releases = append(r.releases, release)
	}
	return nil
}

func (s *Store) publishUsage(r *repo) {
	var u usage
	u.versioned, u.versionedErr = r.size()
	if r.state.unv < 0 {
		var n int64
		if u.unversionedErr = r.objects(func(_ string, size int64) { n += size }); u.unversionedErr == nil {
			r.state.unv = n
		}
	}
	if u.unversionedErr == nil {
		u.unversioned = r.state.unv
	}
	r.state.publish(&u)
}
