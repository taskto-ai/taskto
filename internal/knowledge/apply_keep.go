package knowledge

import (
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/apierr"
)

func (x *applying) keepWhatWasNotSaved(steps []*step) error {
	refused := x.b.refusedSums()
	if x.b.unsaved.Any || len(refused) > 0 {
		if err := x.keepDeleted(steps); err != nil {
			return err
		}
	}
	return x.keepReplaced(steps, slices.Concat(x.b.unsaved.Sums, refused))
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

func (x *applying) keepDeleted(steps []*step) error {
	for _, st := range steps {
		if x.b.results[st.op].Outcome != OutcomeDeleted {
			continue
		}
		_, p, err := x.r.describe(st.remove, st.held.Hash)
		if err != nil {
			return err
		}
		if p == nil {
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
	res.Code, res.Params = apierr.CodeDocKept, pathParams(st.add)
	to, err := x.place(&step{add: st.add, beside: true}, hash)
	switch {
	case err == nil:
		res.Outcome, res.To = OutcomeCopied, to
		return true, nil
	case cannotStandThere(err):
		res.Outcome, res.Version, res.Secrets = OutcomeRefused, "", nil
		return false, nil
	}
	return false, err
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
