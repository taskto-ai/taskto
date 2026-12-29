package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/secretscan"
	"taskto.ai/taskto/internal/whiteboard/scene"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

type OpKind string

const (
	OpPut    OpKind = "put"
	OpDelete OpKind = "delete"
	OpMove   OpKind = "move"
)

type Op struct {
	Kind    OpKind
	Path    string
	From    string
	Base    string
	Content io.Reader
	SHA256  string
}

type Unsaved struct {
	Any  bool
	Sums []string
}

type Outcome string

const (
	OutcomeSaved     Outcome = "saved"
	OutcomeDeleted   Outcome = "deleted"
	OutcomeMoved     Outcome = "moved"
	OutcomeUnchanged Outcome = "unchanged"
	OutcomeCopied    Outcome = "copied"
	OutcomeKept      Outcome = "kept"
	OutcomeRestored  Outcome = "restored"
	OutcomeRefused   Outcome = "refused"
)

type FileResult struct {
	Path    string
	Outcome Outcome
	To      string
	Version string
	Code    apierr.Code
	Params  apierr.Params
	Secrets []secretscan.Finding
	skip    bool
}

type ApplyResult struct {
	Commit string
	Files  []FileResult
}

const maxNumberedTries = 100

func (s *Store) Apply(ctx context.Context, sp access.Space, ops []Op, by Author, message string) (ApplyResult, error) {
	return s.ApplyKeeping(ctx, sp, ops, Unsaved{}, by, message)
}

func (s *Store) ApplyKeeping(ctx context.Context, sp access.Space, ops []Op, unsaved Unsaved, by Author, message string) (ApplyResult, error) {
	if err := checkAccess(sp); err != nil {
		return ApplyResult{}, err
	}
	if err := checkAuthor(by, message); err != nil {
		return ApplyResult{}, err
	}
	b := &batch{
		ctx: ctx, s: s, sp: sp, by: by, message: message, ops: slices.Clone(ops), unsaved: unsaved,
		results: make([]FileResult, len(ops)),
		staged:  make([]*staged, len(ops)),
		lfs:     make([]bool, len(ops)),
		claimed: map[string]bool{},
	}
	defer b.discard()
	for i := range ops {
		if err := ctx.Err(); err != nil {
			return ApplyResult{}, err
		}
		if err := b.prepare(i); err != nil {
			return ApplyResult{}, err
		}
	}
	var commit string
	if b.pending() {
		err := s.writeQ(ctx, sp, -1, false, true, func(r *repo) error {
			var err error
			commit, err = b.run(r)
			return err
		})
		if err != nil {
			return ApplyResult{}, err
		}
	}
	return ApplyResult{Commit: commit, Files: b.report()}, nil
}

type batch struct {
	ctx     context.Context
	s       *Store
	sp      access.Space
	by      Author
	message string
	ops     []Op
	unsaved Unsaved
	results []FileResult
	root    *os.Root
	staged  []*staged
	lfs     []bool
	claimed map[string]bool
}

type step struct {
	op      int
	remove  string
	add     string
	hash    plumbing.Hash
	sg      *staged
	lfs     bool
	held    *object.TreeEntry
	replace *object.TreeEntry
	outcome Outcome
	fresh   bool
	beside  bool
	paired  bool
	twin    int
}

func (st *step) removes() int { return min(len(st.remove), 1) }

func (b *batch) discard() {
	for _, sg := range b.staged {
		if sg != nil {
			sg.discard()
		}
	}
	if b.root != nil {
		_ = b.root.Close()
	}
}

func (b *batch) pending() bool {
	return slices.ContainsFunc(b.results, func(r FileResult) bool { return r.Outcome == "" })
}

func (b *batch) report() []FileResult {
	return slices.DeleteFunc(b.results, func(r FileResult) bool { return r.skip })
}

func (b *batch) refuse(i int, err error) error {
	refusal, ok := classify(err)
	if !ok || errors.Is(err, access.ErrNotFound) || errors.Is(err, ErrReadOnly) || errors.Is(err, quota.ErrUnavailable) {
		return err
	}
	b.results[i].Outcome, b.results[i].Code, b.results[i].Params = OutcomeRefused, refusal.Code, refusal.Params
	return nil
}

func (b *batch) prepare(i int) error {
	op := b.ops[i]
	b.results[i].Path = op.Path
	switch op.Kind {
	case OpPut:
		return b.preparePut(i)
	case OpDelete, OpMove:
		return b.prepareRemoval(i)
	}
	return b.refuse(i, errorf(apierr.CodeBadRequest, nil, "%w: %q isn't a kind of change", ErrInvalid, op.Kind))
}

func (b *batch) vet(i int, names ...string) error {
	if err := checkVersion(b.ops[i].Base); err != nil {
		return err
	}
	for _, name := range names {
		if err := checkPath(name); err != nil {
			return err
		}
		if b.claimed[name] {
			return errorf(apierr.CodeDocConflict, pathParams(name), "%w: %s is changed twice in one save", ErrConflict, name)
		}
	}
	return nil
}

func (b *batch) prepareRemoval(i int) error {
	op := b.ops[i]
	names := []string{op.Path}
	if op.Kind == OpMove {
		names = []string{op.From, op.Path}
		b.results[i].Path, b.results[i].To = op.From, op.Path
	}
	if err := b.vet(i, names...); err != nil {
		return b.refuse(i, err)
	}
	if op.Base == "" {
		return b.refuse(i, errorf(apierr.CodeBadRequest, nil, "%w: a %s needs the version the copy was made from", ErrInvalid, op.Kind))
	}
	if op.Kind == OpMove && (op.From == op.Path || strings.HasPrefix(op.Path, op.From+"/")) {
		return b.refuse(i, errorf(apierr.CodeDocMoveIntoItself, pathParams(op.From), "%w: can't move %s into itself", ErrInvalid, op.From))
	}
	for _, name := range names {
		b.claimed[name] = true
	}
	if op.Kind == OpMove {
		b.ops[i].Base = b.s.settle(b.sp, op.From, op.Base)
	}
	return nil
}

func (b *batch) stage(name string, src io.Reader) (*staged, error) {
	limit := b.s.limits().MaxFileSize
	switch {
	case shapes.IsPath(name):
		limit = scene.MaxFileBytes
	case IsMarkdown(name):
		limit = b.s.limits().LargeFileSize
	}
	sg, err := b.s.stageIn(b.ctx, b.sp, b.root, name, src, limit)
	if err != nil {
		return nil, err
	}
	if b.root == nil {
		b.root = sg.root
	}
	sg.own = false
	return sg, nil
}

func (b *batch) preparePut(i int) error {
	op := b.ops[i]
	if err := b.vet(i, op.Path); err != nil {
		return b.refuse(i, err)
	}
	if op.Content == nil {
		return b.refuse(i, errorf(apierr.CodeBadRequest, nil, "%w: a put needs its content", ErrInvalid))
	}
	b.claimed[op.Path] = true
	sg, err := b.stage(op.Path, op.Content)
	if err != nil {
		return b.refuse(i, err)
	}
	b.staged[i] = sg
	if op.SHA256 != "" && !strings.EqualFold(op.SHA256, sg.ptr.oid) {
		return b.refuse(i, errorf(apierr.CodeBadRequest, nil, "%w: the content of %s isn't what its SHA-256 says", ErrInvalid, op.Path))
	}
	if err := b.checkContent(i, sg); err != nil {
		return b.refuse(i, err)
	}
	return nil
}

func (b *batch) checkContent(i int, sg *staged) error {
	name := b.ops[i].Path
	var content []byte
	if shapes.IsPath(name) || IsMarkdown(name) || sg.ptr.size <= maxPointerSize {
		var err error
		if content, err = sg.bytes(); err != nil {
			return err
		}
	}
	if err := b.checkBytes(name, content); err != nil {
		return err
	}
	_, isPtr := parsePointer(content)
	b.lfs[i] = b.s.unversioned(name, sg.ptr.size) || (isPtr && !IsMarkdown(name))
	if b.lfs[i] {
		return nil
	}
	found, err := b.s.scanUploadFrom(b.ctx, b.sp, name, func() ([]byte, error) {
		if content != nil {
			return content, nil
		}
		return sg.bytes()
	})
	if err != nil {
		return err
	}
	b.results[i].Secrets = found
	return nil
}

func (b *batch) checkBytes(name string, content []byte) error {
	if err := b.s.checkWrite(b.sp, name, content, b.by, ""); err != nil {
		return err
	}
	return checkWhiteboard(name, content)
}

func (b *batch) run(r *repo) (string, error) {
	head, err := r.head()
	if err != nil {
		return "", err
	}
	root := plumbing.ZeroHash
	if head != nil {
		root = head.TreeHash
	}
	steps, err := b.classify(r, root)
	if err == nil {
		steps, err = b.pair(r, steps)
	}
	if err != nil {
		return "", err
	}
	x := &applying{b: b, r: r, root: root}
	slices.SortStableFunc(steps, func(a, c *step) int { return cmp.Compare(c.removes(), a.removes()) })
	for _, st := range steps {
		if err := x.try(st); err != nil {
			return "", err
		}
	}
	if err := x.keepWhatWasNotSaved(steps); err != nil {
		return "", err
	}
	if len(x.edits) == 0 {
		return "", nil
	}
	if len(x.rewrite) > 0 {
		if err := r.planRewrite(rewritePlan{after: head.Hash.String(), paths: x.rewrite}); err != nil {
			return "", err
		}
	}
	for _, e := range x.edits {
		if e.hash.IsZero() {
			if err := b.s.removed(b.sp, e.name); err != nil {
				return "", err
			}
		}
	}
	commit, err := r.change(head, x.edits, b.by, orDefault(b.message, "Save changes"))
	if len(x.rewrite) > 0 {
		commit = r.afterChange(b.sp, commit, err)
	}
	if err != nil {
		return "", err
	}
	if head != nil && commit == head.Hash.String() {
		return "", nil
	}
	return commit, nil
}

func (b *batch) classify(r *repo, root plumbing.Hash) ([]*step, error) {
	var steps []*step
	for i, op := range b.ops {
		if b.results[i].Outcome != "" {
			continue
		}
		var st *step
		var err error
		switch op.Kind {
		case OpDelete:
			st, err = b.classifyDelete(r, root, i)
		case OpMove:
			st, err = b.classifyMove(r, root, i)
		default:
			st, err = b.classifyPut(r, root, i)
		}
		if err != nil {
			if rerr := b.refuse(i, err); rerr != nil {
				return nil, rerr
			}
			continue
		}
		if st != nil {
			steps = append(steps, st)
		}
	}
	return steps, nil
}

func (b *batch) classifyDelete(r *repo, root plumbing.Hash, i int) (*step, error) {
	op := b.ops[i]
	cur, err := r.lookup(root, op.Path)
	switch {
	case err != nil:
		return nil, err
	case cur == nil:
		b.results[i].Outcome = OutcomeUnchanged
		return nil, nil
	case cur.Mode == filemode.Dir:
		return nil, errorf(apierr.CodeDocDeleteFolder, pathParams(op.Path), "%w: %s is a folder; delete its documents", ErrInvalid, op.Path)
	case cur.Hash.String() != op.Base:
		b.results[i].Outcome = OutcomeKept
		return nil, nil
	}
	return &step{op: i, remove: op.Path, held: cur, outcome: OutcomeDeleted}, nil
}

func (b *batch) classifyMove(r *repo, root plumbing.Hash, i int) (*step, error) {
	op := b.ops[i]
	cur, err := r.lookup(root, op.From)
	switch {
	case err != nil:
		return nil, err
	case cur == nil:
		return nil, errorf(apierr.CodeDocDeleted, pathParams(op.From), "%w: %s was deleted since version %s", ErrConflict, op.From, op.Base)
	case cur.Mode == filemode.Dir:
		return nil, errorf(apierr.CodeBadRequest, nil, "%w: %s is a folder; a save moves files", ErrInvalid, op.From)
	case cur.Hash.String() != op.Base:
		return nil, errorf(apierr.CodeDocChanged, pathParams(op.From), "%w: %s has changed since version %s", ErrConflict, op.From, op.Base)
	}
	entry, p, err := r.describe(op.From, cur.Hash)
	if err != nil {
		return nil, err
	}
	if (p != nil) != b.s.unversioned(op.Path, entry.Size) {
		return nil, errorf(apierr.CodeDocMoveKind, pathParams(op.From), "%w: %s can't change between a kept-outside-git file and a versioned one by moving", ErrInvalid, op.From)
	}
	if IsMarkdown(op.Path) || shapes.IsPath(op.Path) {
		content, err := r.blobBytes(cur.Hash)
		if err != nil {
			return nil, err
		}
		if err := b.checkBytes(op.Path, content); err != nil {
			return nil, err
		}
	}
	return &step{op: i, remove: op.From, add: op.Path, hash: cur.Hash, held: cur, outcome: OutcomeMoved}, nil
}

func (b *batch) classifyPut(r *repo, root plumbing.Hash, i int) (*step, error) {
	op, sg := b.ops[i], b.staged[i]
	cur, err := r.lookup(root, op.Path)
	if err != nil {
		return nil, err
	}
	file := cur != nil && cur.Mode != filemode.Dir
	if file {
		same, err := r.sameContent(cur.Hash, op.Path, sg.ptr)
		if err != nil {
			return nil, err
		}
		if same {
			b.results[i].Outcome = OutcomeUnchanged
			return nil, nil
		}
	}
	st := &step{op: i, add: op.Path, sg: sg, lfs: b.lfs[i]}
	switch {
	case op.Base == "" && cur == nil:
		st.outcome, st.fresh = OutcomeSaved, true
	case op.Base == "":
		st.beside = true
	case cur == nil:
		st.outcome = OutcomeRestored
	case file && cur.Hash.String() == op.Base:
		st.outcome, st.replace = OutcomeSaved, cur
	default:
		st.beside = true
	}
	return st, nil
}

func (r *repo) sameContent(h plumbing.Hash, name string, ptr pointer) (bool, error) {
	entry, p, err := r.describe(name, h)
	if err != nil || entry.Size != ptr.size {
		return false, err
	}
	if p != nil {
		return p.oid == ptr.oid, nil
	}
	sum, err := r.contentSum(h)
	return sum == ptr.oid, err
}

func (r *repo) contentSum(h plumbing.Hash) (string, error) {
	content, err := r.blobBytes(h)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:]), nil
}

func (b *batch) pair(r *repo, steps []*step) ([]*step, error) {
	var fresh []*step
	for _, st := range steps {
		if st.fresh {
			fresh = append(fresh, st)
		}
	}
	if len(fresh) == 0 {
		return steps, nil
	}
	for _, d := range steps {
		if d.outcome != OutcomeDeleted {
			continue
		}
		entry, p, err := r.describe(d.remove, d.held.Hash)
		if err != nil {
			return nil, err
		}
		sum := ""
		if p != nil {
			sum = p.oid
		}
		for _, f := range fresh {
			if f.paired || f.sg.ptr.size != entry.Size || f.lfs != (p != nil) {
				continue
			}
			if sum == "" {
				if sum, err = r.contentSum(d.held.Hash); err != nil {
					return nil, err
				}
			}
			if sum != f.sg.ptr.oid {
				continue
			}
			d.add, d.hash, d.outcome, d.twin, f.paired = f.add, d.held.Hash, OutcomeMoved, f.op+1, true
			b.results[f.op].skip = true
			b.results[d.op].To = f.add
			b.results[d.op].Secrets = b.results[f.op].Secrets
			break
		}
	}
	return slices.DeleteFunc(steps, func(st *step) bool { return st.paired }), nil
}

type applying struct {
	b       *batch
	r       *repo
	root    plumbing.Hash
	edits   []edit
	rewrite []string
	added   int64
}

func (x *applying) try(st *step) error {
	root, edits, rewrite := x.root, len(x.edits), len(x.rewrite)
	err := x.do(st)
	if err == nil {
		return nil
	}
	x.root, x.edits, x.rewrite = root, x.edits[:edits], x.rewrite[:rewrite]
	b := x.b
	b.results[st.op].Version = ""
	if rerr := b.refuse(st.op, err); rerr != nil {
		return rerr
	}
	if st.twin > 0 {
		twin := st.twin - 1
		b.results[twin].skip = false
		b.results[twin].Outcome, b.results[twin].Code, b.results[twin].Params = OutcomeRefused, b.results[st.op].Code, b.results[st.op].Params
	}
	return nil
}

func (x *applying) do(st *step) error {
	b := x.b
	if !IsMarkdown(cmp.Or(st.add, st.remove)) {
		x.r.collect = true
	}
	if st.remove != "" {
		if st.add == "" && st.held != nil {
			if err := x.r.refuseUnversionedRemoval(st.remove, st.held.Hash); err != nil {
				return err
			}
		}
		if err := x.set(st.remove, plumbing.ZeroHash); err != nil {
			return err
		}
	}
	res := &b.results[st.op]
	if st.add == "" {
		res.Outcome = st.outcome
		return nil
	}
	hash := st.hash
	if hash.IsZero() {
		var err error
		if hash, err = x.store(st); err != nil {
			return err
		}
	}
	name, err := x.place(st, hash)
	if err != nil {
		return err
	}
	x.edits[len(x.edits)-1].from = st.remove
	if err := x.r.keepWhiteboard(name, hash, st.remove); err != nil {
		return err
	}
	if st.replace != nil && name == st.add {
		becomes, err := x.r.becomesUnversioned(name, st.replace.Hash, hash)
		if err != nil {
			return err
		}
		if becomes {
			if err := x.r.refuseIfHeld(name); err != nil {
				return err
			}
			x.rewrite = append(x.rewrite, name)
		}
	}
	res.Outcome, res.Version = st.outcome, hash.String()
	switch {
	case st.sg == nil:
		res.To = name
	case name != st.add:
		res.Outcome, res.To = OutcomeCopied, name
	}
	return nil
}

func (x *applying) set(name string, h plumbing.Hash) error {
	elems := strings.Split(name, "/")
	root, err := x.r.setPath(x.root, elems, name, h, len(elems))
	if err != nil {
		return err
	}
	x.root = root
	x.edits = append(x.edits, edit{name: name, hash: h})
	return nil
}

func (x *applying) fits(n int64) error {
	size, err := x.r.size()
	if err != nil {
		return err
	}
	if limit := x.b.s.limits().MaxRepoSize; size+x.added+n+changeOverhead > limit {
		return fmt.Errorf("%w (limit %d bytes)", ErrRepoFull, limit)
	}
	x.added += n
	return nil
}

func (x *applying) store(st *step) (plumbing.Hash, error) {
	b := x.b
	if st.lfs {
		if err := x.fits(maxPointerSize); err != nil {
			return plumbing.ZeroHash, err
		}
		return b.s.unversionedStore(b.sp, st.add, st.sg)(x.r, st.replace)
	}
	if err := x.fits(st.sg.ptr.size); err != nil {
		return plumbing.ZeroHash, err
	}
	if err := b.s.reserveQuota(x.r, b.sp, st.sg.ptr.size+changeOverhead); err != nil {
		return plumbing.ZeroHash, err
	}
	content, err := st.sg.bytes()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return x.r.storeBlob(content)
}

func (x *applying) place(st *step, hash plumbing.Hash) (string, error) {
	first := 1
	if st.beside {
		first = 2
	}
	last := errorf(apierr.CodeDocExists, pathParams(st.add), "%w: %s already exists", ErrConflict, st.add)
	for n := first; n <= maxNumberedTries; n++ {
		name := st.add
		if n > 1 {
			name = numberedName(st.add, n)
			if x.b.claimed[name] {
				continue
			}
			if err := checkPath(name); err != nil {
				return "", err
			}
		}
		cur, err := x.r.lookup(x.root, name)
		if err != nil {
			return "", err
		}
		if cur != nil && (n != 1 || st.replace == nil) {
			continue
		}
		if err = x.set(name, hash); err == nil {
			return name, nil
		}
		if !errors.Is(err, ErrConflict) || st.replace != nil {
			return "", err
		}
		last = err
	}
	return "", last
}

const nameLimit = 255

func numberedName(name string, n int) string {
	dir, file := path.Split(name)
	suffix := fmt.Sprintf(" (%d)", n)
	stem, ext := file, ""
	if dot := strings.LastIndexByte(file, '.'); dot > 0 && len(utf16.Encode([]rune(file[dot:]))) <= 12 {
		stem, ext = file[:dot], file[dot:]
	}
	return dir + truncated(stem, nameLimit-len(suffix)-len(ext)) + suffix + ext
}

func truncated(text string, budget int) string {
	for len(text) > budget {
		_, n := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-n]
	}
	return text
}
