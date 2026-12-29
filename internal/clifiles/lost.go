package clifiles

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"

	"taskto.ai/taskto/internal/knowledge"
)

type lost struct{ knowledge.Unsaved }

func (l *lost) add(sum string) {
	l.Any = true
	l.Sums = append(l.Sums, sum)
}

func (l *lost) addAll(st *folderState) {
	for _, f := range st.files {
		l.add(f.sha)
	}
}

func (l *lost) until(saved []*folderState) knowledge.Unsaved {
	all := knowledge.Unsaved{Any: l.Any, Sums: slices.Clone(l.Sums)}
	for _, st := range saved {
		for _, f := range st.files {
			all.Sums = append(all.Sums, f.sha)
		}
	}
	return all
}

func (l *lost) read(r io.Reader) error {
	sum, err := sumOf(r)
	if err == nil {
		l.add(sum)
	}
	return err
}

func sumOf(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func receiversFirst(states []*folderState) []*folderState {
	left := slices.Clone(states)
	slices.SortStableFunc(left, func(a, b *folderState) int { return len(a.deletions()) - len(b.deletions()) })
	var out []*folderState
	for len(left) > 0 {
		next := max(0, slices.IndexFunc(left, func(st *folderState) bool {
			return !slices.ContainsFunc(left, func(other *folderState) bool { return other != st && other.receivesFrom(st) })
		}))
		out = append(out, left[next])
		left = slices.Delete(left, next, next+1)
	}
	return out
}

func (st *folderState) receivesFrom(from *folderState) bool {
	erased := map[string]bool{}
	for _, name := range from.deletions() {
		erased[from.manifest[name].sha256] = true
	}
	for name := range from.files {
		if old, ok := from.manifest[name]; ok {
			erased[old.sha256] = true
		}
	}
	for _, f := range st.files {
		if erased[f.sha] {
			return true
		}
	}
	return false
}
