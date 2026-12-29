package knowledge

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/apierr"
)

func (x *applying) keepWhatWasNotSaved(steps []*step) error {
	refused := x.b.refusedSums()
	unsaved := Unsaved{Any: x.b.unsaved.Any || len(refused) > 0, Sums: slices.Concat(x.b.unsaved.Sums, refused)}
	if err := x.keepDeleted(steps, unsaved); err != nil {
		return err
	}
	return x.keepReplaced(steps, unsaved.Sums)
}

func (b *batch) refusedSums() []string {
	var sums []string
	for i, op := range b.ops {
		if op.Kind != OpPut || b.results[i].Outcome != OutcomeRefused {
			continue
		}
		sum := strings.ToLower(op.SHA256)
		if b.staged[i] != nil {
			sum = b.staged[i].ptr.oid
		}
		sums = append(sums, sum)
	}
	return sums
}

func (x *applying) keepDeleted(steps []*step, unsaved Unsaved) error {
	if !unsaved.Any && len(unsaved.Sums) == 0 {
		return nil
	}
	for _, st := range steps {
		if x.b.results[st.op].Outcome != OutcomeDeleted {
			continue
		}
		_, p, err := x.r.describe(st.remove, st.held.Hash)
		if err != nil {
			return err
		}
		if p == nil || (!unsaved.Any && !slices.Contains(unsaved.Sums, p.oid)) {
			continue
		}
		res := &x.b.results[st.op]
		*res = FileResult{Path: res.Path, Outcome: OutcomeRefused, Code: apierr.CodeDocKept, Params: pathParams(st.remove)}
		if res.To, err = x.putBack(st.remove, st.held.Hash); err != nil {
			return err
		}
	}
	return nil
}

func (x *applying) keepReplaced(steps []*step, unsaved []string) error {
	if len(unsaved) == 0 {
		return nil
	}
	replaced := map[string][]*step{}
	for _, st := range steps {
		if st.replace == nil || x.b.results[st.op].Outcome == OutcomeRefused {
			continue
		}
		sum, err := x.sumErased(st)
		if err != nil {
			return err
		}
		if sum != "" {
			replaced[sum] = append(replaced[sum], st)
		}
	}
	for ; len(unsaved) > 0; unsaved = unsaved[1:] {
		for _, st := range replaced[unsaved[0]] {
			saved, err := x.saveBeside(st)
			if err != nil {
				return err
			}
			if !saved {
				unsaved = append(unsaved, st.sg.ptr.oid)
			}
		}
		delete(replaced, unsaved[0])
	}
	return nil
}

func (x *applying) sumErased(st *step) (string, error) {
	_, p, err := x.r.describe(st.add, st.replace.Hash)
	switch {
	case err != nil:
		return "", err
	case p != nil:
		return p.oid, nil
	case slices.Contains(x.rewrite, st.add):
		return x.r.contentSum(st.replace.Hash)
	}
	return "", nil
}

func (x *applying) saveBeside(st *step) (bool, error) {
	res := &x.b.results[st.op]
	hash := plumbing.NewHash(res.Version)
	if _, err := x.putBack(st.add, st.replace.Hash); err != nil {
		return false, err
	}
	to, err := x.beside(st, hash)
	if err == nil {
		res.Outcome, res.To, res.Code, res.Params = OutcomeCopied, to, apierr.CodeDocKept, pathParams(st.add)
		return true, nil
	}
	if cannotStandThere(err) {
		err = errorf(apierr.CodeDocKept, pathParams(st.add), "%w: %s holds what another change could not save", ErrConflict, st.add)
	}
	res.Version, res.Secrets = "", nil
	return false, x.b.refuse(st.op, err)
}

func (x *applying) beside(st *step, hash plumbing.Hash) (string, error) {
	if name, err := x.sameBeside(st.add, hash); name != "" || err != nil {
		return name, err
	}
	if st.lfs {
		limit := x.b.s.limits().MaxUnversionedSize
		if used, err := x.r.unversionedSize(); err != nil {
			return "", err
		} else if used > limit {
			return "", fmt.Errorf("%w: its unversioned files would be over %d bytes", ErrRepoFull, limit)
		}
	}
	if err := x.b.s.reserveQuota(x.r, x.b.sp, changeOverhead); err != nil {
		return "", err
	}
	return x.place(&step{add: st.add, beside: true}, hash)
}

func (x *applying) sameBeside(name string, hash plumbing.Hash) (string, error) {
	for n := 2; n <= maxNumberedTries; n++ {
		numbered := numberedName(name, n)
		cur, err := x.r.lookup(x.root, numbered)
		if err != nil || cur == nil {
			return "", err
		}
		if cur.Hash == hash && !x.b.claimed[numbered] {
			return numbered, nil
		}
	}
	return "", nil
}

func (x *applying) putBack(name string, h plumbing.Hash) (string, error) {
	elems := strings.Split(name, "/")
	root, err := x.r.setPath(x.root, elems, name, h, len(elems))
	if errors.Is(err, ErrConflict) {
		return x.putBackBeside(name, h)
	}
	if err != nil {
		return "", err
	}
	x.root = root
	x.edits = slices.DeleteFunc(x.edits, func(e edit) bool { return e.name == name })
	x.rewrite = slices.DeleteFunc(x.rewrite, func(n string) bool { return n == name })
	return "", nil
}

func (x *applying) putBackBeside(name string, h plumbing.Hash) (string, error) {
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		kept, err := x.place(&step{add: path.Join(dir, path.Base(name)), beside: true}, h)
		if dir == "." || !cannotStandThere(err) {
			return kept, err
		}
	}
}

func cannotStandThere(err error) bool {
	return errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid)
}
