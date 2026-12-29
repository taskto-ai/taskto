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
	if err := x.keepDeleted(steps, len(refused) > 0); err != nil {
		return err
	}
	return x.keepReplaced(steps, refused)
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

func (x *applying) keepDeleted(steps []*step, refused bool) error {
	for _, st := range steps {
		if x.b.results[st.op].Outcome != OutcomeDeleted || !refused && !x.b.ops[st.op].Careful {
			continue
		}
		_, p, err := x.r.describe(st.remove, st.held.Hash)
		if err != nil {
			return err
		}
		if p == nil {
			continue
		}
		if err := x.putBack(st, st.remove, st.held.Hash); err != nil {
			return err
		}
	}
	return nil
}

func (x *applying) keepReplaced(steps []*step, refused []string) error {
	if len(refused) == 0 {
		return nil
	}
	replacing := map[string][]*step{}
	for _, st := range steps {
		if st.replace == nil {
			continue
		}
		sum, err := x.sumErased(st)
		if err != nil {
			return err
		}
		if sum != "" {
			replacing[sum] = append(replacing[sum], st)
		}
	}
	for ; len(refused) > 0; refused = refused[1:] {
		sum := refused[0]
		for _, st := range replacing[sum] {
			if err := x.putBack(st, st.add, st.replace.Hash); err != nil {
				return err
			}
			refused = append(refused, st.sg.ptr.oid)
		}
		delete(replacing, sum)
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

func (x *applying) putBack(st *step, name string, h plumbing.Hash) error {
	res := &x.b.results[st.op]
	*res = FileResult{Path: res.Path, Outcome: OutcomeRefused, Code: apierr.CodeDocKept, Params: pathParams(name)}
	elems := strings.Split(name, "/")
	root, err := x.r.setPath(x.root, elems, name, h, len(elems))
	if errors.Is(err, ErrConflict) {
		res.To, err = x.putBackBeside(name, h)
		return err
	}
	if err != nil {
		return err
	}
	x.root = root
	x.edits = slices.DeleteFunc(x.edits, func(e edit) bool { return e.name == name })
	x.rewrite = slices.DeleteFunc(x.rewrite, func(n string) bool { return n == name })
	return nil
}

func (x *applying) putBackBeside(name string, h plumbing.Hash) (string, error) {
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		kept, err := x.place(&step{add: path.Join(dir, path.Base(name)), beside: true}, h)
		if dir == "." || !errors.Is(err, ErrConflict) {
			return kept, err
		}
	}
}
