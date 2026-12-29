package clifiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/secretscan"
)

const (
	trailerLimit = 64 << 10
	settleTime   = 15 * time.Second
)

type folderState struct {
	row      *copyRow
	sp       access.Space
	marks    agentprivate.Marks
	manifest map[string]fileRow
	files    map[string]spooled
	ops      []knowledge.Op
}

type spooled struct {
	name  string
	sha   string
	size  int64
	mtime int64
}

type lazyFile struct {
	name string
	f    *os.File
}

func (l *lazyFile) Read(p []byte) (int, error) {
	if l.f == nil {
		f, err := os.Open(l.name)
		if err != nil {
			return 0, err
		}
		l.f = f
	}
	return l.f.Read(p)
}

func (l *lazyFile) close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}

func (s *Service) Finish(ctx context.Context, t Turn) cliworker.FilesSummary {
	defer s.lock(t.Conversation)()
	rows, err := s.rows(ctx, t.Conversation)
	if err != nil {
		return failedIf(ctx, t, err)
	}
	defer s.noteGiven(t.Conversation, false)
	taken := s.wasGiven(t.Conversation) && (len(rows) == 0 || slices.ContainsFunc(rows, func(r *copyRow) bool { return !r.ready }))
	var summary cliworker.FilesSummary
	if len(rows) > 0 {
		if summary, err = s.finishLocked(ctx, t, rows, new(finished)); err != nil {
			return failedIf(ctx, t, err)
		}
	}
	if taken && summary.Unavailable == "" {
		slog.WarnContext(ctx, "cli files: the working folder was released while its turn ran", "conversation", t.Conversation)
		summary.Unavailable = ReasonFailed
	}
	return summary
}

func (s *Service) noteGiven(conversation int64, given bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !given {
		delete(s.given, conversation)
		return
	}
	if s.given == nil {
		s.given = map[int64]bool{}
	}
	s.given[conversation] = true
}

func (s *Service) wasGiven(conversation int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.given[conversation]
}

func failedIf(ctx context.Context, t Turn, err error) cliworker.FilesSummary {
	if err == nil {
		return cliworker.FilesSummary{}
	}
	slog.WarnContext(ctx, "cli files: the working folder's changes could not be saved", "conversation", t.Conversation, "err", err)
	return cliworker.FilesSummary{Unavailable: ReasonFailed}
}

func (s *Service) states(ctx context.Context, t Turn, rows []*copyRow) ([]*folderState, error) {
	var out []*folderState
	for _, r := range rows {
		if !r.ready {
			continue
		}
		sp, err := s.o.Spaces.Check(ctx, t.User, r.space)
		if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrDisabled) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if sp.Generation != r.generation {
			continue
		}
		denied, err := s.denied(ctx, t.Workspace, sp)
		if err != nil {
			return nil, err
		}
		if denied {
			continue
		}
		st := &folderState{row: r, sp: sp, files: map[string]spooled{}}
		if st.marks, err = agentprivate.Load(ctx, s.o.DB, sp); err != nil {
			return nil, err
		}
		if st.manifest, err = s.manifest(ctx, r.id); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *Service) finishLocked(ctx context.Context, t Turn, rows []*copyRow, out *finished) (cliworker.FilesSummary, error) {
	var summary cliworker.FilesSummary
	if off, err := s.o.Spaces.Disabled(ctx, t.User); err != nil || off {
		return cliworker.FilesSummary{Unavailable: ReasonDisabled}, err
	}
	states, err := s.states(ctx, t, rows)
	if err != nil || len(states) == 0 {
		return summary, err
	}
	worker, acct, err := s.placeOfRows(ctx, t, rows)
	switch {
	case errors.Is(err, ErrNodeGone):
		slog.WarnContext(ctx, "cli files: the computer of a working folder is gone; its rows are dropped", "conversation", t.Conversation)
		return summary, s.deleteCopies(ctx, ids(rows)...)
	case errors.Is(err, ErrNodeOffline):
		out.cause = err
		return retryLater(ctx, t, err)
	case err != nil:
		return summary, err
	}
	dir, err := os.MkdirTemp("", "taskto-cli-files-")
	if err != nil {
		return summary, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	got, err := s.collect(ctx, t, worker, acct, states, rows, dir)
	switch {
	case errors.Is(err, cliworker.ErrFilesMissing):
		slog.WarnContext(ctx, "cli files: the working folder is gone from the worker; it is sent again", "conversation", t.Conversation)
		return summary, s.deleteCopies(ctx, ids(rows)...)
	case err != nil:
		out.cause = err
		return retryLater(ctx, t, err)
	}
	summary.Changes = got.refused
	if !out.goesOn {
		summary.Changes = append(summary.Changes, refusedLoose(got.loose)...)
	}
	summary.Skipped = got.skipped
	out.unsaved = unsaved{}
	if err := s.save(ctx, t, states, got, &summary, out.unsaved); err != nil {
		return summary, err
	}
	out.stray, out.loose, out.skipped = got.stray, got.loose, got.skipped
	return summary, nil
}

type finished struct {
	goesOn  bool
	stray   []string
	loose   []string
	skipped []cliworker.FilesSkip
	cause   error
	unsaved unsaved
}

func (f finished) occupied() map[string]bool {
	names := map[string]bool{}
	add := func(p string) {
		top, _, _ := strings.Cut(p, "/")
		names[strings.ToLower(top)] = true
	}
	for _, p := range f.loose {
		add(p)
	}
	for _, sk := range f.skipped {
		if sk.Space == 0 {
			add(sk.Path)
		}
	}
	return names
}

type unsaved map[int64]map[string]bool

func (u unsaved) add(space int64, path string) {
	if u[space] == nil {
		u[space] = map[string]bool{}
	}
	u[space][path] = true
}

func refusedLoose(paths []string) []cliworker.FilesChange {
	out := make([]cliworker.FilesChange, 0, len(paths))
	for _, p := range paths {
		out = append(out, cliworker.FilesChange{Path: p, Outcome: string(knowledge.OutcomeRefused), Code: CodeOutside})
	}
	return out
}

func capChanges(summary *cliworker.FilesSummary) {
	over := len(summary.Changes) - maxChanges
	if over <= 0 {
		return
	}
	slices.SortStableFunc(summary.Changes, func(a, b cliworker.FilesChange) int { return cutLast(a) - cutLast(b) })
	summary.Changes = summary.Changes[:maxChanges]
	summary.More += over
}

func cutLast(c cliworker.FilesChange) int {
	switch {
	case c.Code == CodeSaveFailed:
		return 0
	case c.Outcome == string(knowledge.OutcomeRefused):
		return 1
	case len(c.SecretFindings) > 0:
		return 2
	}
	return 3
}

func retryLater(ctx context.Context, t Turn, cause error) (cliworker.FilesSummary, error) {
	slog.WarnContext(ctx, "cli files: the working folder could not be collected; the save is tried again", "conversation", t.Conversation, "err", cause)
	return cliworker.FilesSummary{Unavailable: ReasonCollect}, nil
}

func ids(rows []*copyRow) []int64 {
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.id)
	}
	return out
}

type collected struct {
	report  cliworker.CollectReport
	refused []cliworker.FilesChange
	skipped []cliworker.FilesSkip
	stray   []string
	loose   []string
	unsaved lost
}

func (s *Service) collect(ctx context.Context, t Turn, worker Worker, acct cliowner.Account, states []*folderState, rows []*copyRow, dir string) (collected, error) {
	byFolder := map[string]*folderState{}
	var manifest []cliworker.FileState
	for _, st := range states {
		byFolder[st.row.folder] = st
		for _, f := range st.manifest {
			manifest = append(manifest, cliworker.FileState{Path: joinPath(st.row.folder, f.path), Size: f.size, SHA256: f.sha256, MTime: f.mtime})
		}
	}
	ignored := map[string]map[string]fileRow{}
	for _, r := range rows {
		if byFolder[r.folder] == nil {
			sent, err := s.manifest(ctx, r.id)
			if err != nil {
				return collected{}, err
			}
			ignored[r.folder] = sent
		}
	}
	var got collected
	lim := s.limits()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := worker.FilesCollect(ctx, acct, t.Conversation, lim, manifest, pw)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	report, rerr := cliworker.ReadCollected(pr, lim, func(f cliworker.CollectedFile, r io.Reader) error {
		folder, rel, ok := splitFolder(f.Path)
		st := byFolder[folder]
		sent, left := ignored[folder]
		switch {
		case left:
			sum, err := sumOf(r)
			if err == nil && sent[rel].sha256 != sum {
				got.unsaved.add(sum)
			}
			return err
		case !ok || st == nil:
			got.loose = append(got.loose, f.Path)
			return got.unsaved.read(r)
		case nativeSkill(rel) || st.marks.Hidden(rel) || knowledge.IsPersonalFile(st.sp, rel):
			if nativeSkill(rel) {
				got.stray = append(got.stray, f.Path)
			}
			got.refused = append(got.refused, cliworker.FilesChange{Space: st.sp.ID, Path: rel, Outcome: string(knowledge.OutcomeRefused), Code: CodePrivate})
			return got.unsaved.read(r)
		}
		sp, err := spool(dir, r)
		if err != nil {
			return err
		}
		sp.mtime = f.ModTime.UnixNano()
		st.files[rel] = sp
		return nil
	})
	if rerr == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(pr, trailerLimit))
	}
	_ = pr.CloseWithError(rerr)
	werr := <-done
	if errors.Is(werr, cliworker.ErrFilesMissing) || errors.Is(rerr, cliworker.ErrFilesMissing) {
		return collected{}, cliworker.ErrFilesMissing
	}
	if rerr != nil {
		return collected{}, rerr
	}
	if werr != nil {
		return collected{}, werr
	}
	got.report = report
	for _, sk := range report.Skipped {
		if sk.Reason != cliworker.SkipLink && sk.Reason != cliworker.SkipNotRegular {
			got.unsaved.Any = true
		}
		folder, rel, ok := splitFolder(sk.Path)
		if st := byFolder[folder]; ok && st != nil {
			if nativeSkill(rel) {
				got.stray = append(got.stray, sk.Path)
			}
			got.skipped = append(got.skipped, cliworker.FilesSkip{Space: st.sp.ID, Path: rel, Reason: string(sk.Reason)})
		} else if ignored[folder] == nil {
			got.skipped = append(got.skipped, cliworker.FilesSkip{Path: sk.Path, Reason: string(sk.Reason)})
		}
	}
	if !report.Truncated {
		for _, p := range report.Gone {
			folder, rel, ok := splitFolder(p)
			if st := byFolder[folder]; ok && st != nil && !nativeSkill(rel) && !st.marks.Hidden(rel) && !knowledge.IsPersonalFile(st.sp, rel) {
				if m, known := st.manifest[rel]; known {
					st.ops = append(st.ops, knowledge.Op{Kind: knowledge.OpDelete, Path: rel, Base: m.version})
				}
			}
		}
	}
	return got, nil
}

func spool(dir string, r io.Reader) (spooled, error) {
	f, err := os.CreateTemp(dir, "f")
	if err != nil {
		return spooled{}, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return spooled{}, err
	}
	return spooled{name: f.Name(), sha: hex.EncodeToString(h.Sum(nil)), size: n}, nil
}

func (s *Service) recheck(ctx context.Context, t Turn, st *folderState) (access.Space, bool, error) {
	sp, err := s.o.Spaces.Check(ctx, t.User, st.row.space)
	if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrDisabled) {
		return access.Space{}, false, nil
	}
	if err != nil {
		return access.Space{}, false, err
	}
	return sp, sp.Generation == st.row.generation, nil
}

func (s *Service) save(ctx context.Context, t Turn, states []*folderState, got collected, summary *cliworker.FilesSummary, left unsaved) error {
	if off, err := s.o.Spaces.Disabled(ctx, t.User); err != nil || off {
		if off {
			*summary = cliworker.FilesSummary{Unavailable: ReasonDisabled}
		}
		return err
	}
	var author knowledge.Author
	var lazies []*lazyFile
	defer func() {
		for _, l := range lazies {
			l.close()
		}
	}()
	var changes []change
	var failed error
	base := map[int64]string{}
	unsaved := got.unsaved
	for _, st := range states {
		if !st.sp.Access.Allows(access.Write) {
			unsaved.addAll(st)
		}
	}
	order := receiversFirst(states)
	for i, st := range order {
		for _, rel := range slices.Sorted(maps.Keys(st.files)) {
			f := st.files[rel]
			l := &lazyFile{name: f.name}
			lazies = append(lazies, l)
			st.ops = append(st.ops, knowledge.Op{Kind: knowledge.OpPut, Path: rel, Base: st.manifest[rel].version, Content: l, SHA256: f.sha})
		}
		if len(st.ops) == 0 {
			changes = append(changes, change{copyID: st.row.id})
			continue
		}
		sp, live, err := s.recheck(ctx, t, st)
		if err != nil {
			failed = err
			break
		}
		if !live {
			unsaved.addAll(st)
			continue
		}
		st.sp = sp
		if !sp.Access.Allows(access.Write) {
			unsaved.addAll(st)
			for _, op := range st.ops {
				summary.Changes = append(summary.Changes, cliworker.FilesChange{Space: st.sp.ID, Path: op.Path, Outcome: string(knowledge.OutcomeRefused), Code: CodeReadOnly})
			}
			changes = append(changes, change{copyID: st.row.id, deletes: st.deletions()})
			continue
		}
		if author.Email == "" {
			if author, err = s.o.Author(ctx, t.User); err != nil {
				failed = err
				break
			}
			author.Agent = t.Agent
		}
		res, err := s.o.Knowledge.ApplyKeeping(ctx, st.sp, st.ops, unsaved.until(order[i+1:]), author, "")
		if err != nil {
			slog.WarnContext(ctx, "cli files: a space's changes could not be saved", "conversation", t.Conversation, "space", st.sp.ID, "err", err)
			unsaved.addAll(st)
			for _, op := range st.ops {
				left.add(st.sp.ID, op.Path)
				summary.Changes = append(summary.Changes, cliworker.FilesChange{Space: st.sp.ID, Path: op.Path, Outcome: string(knowledge.OutcomeRefused), Code: CodeSaveFailed})
			}
			changes = append(changes, change{copyID: st.row.id})
			continue
		}
		for _, f := range res.Files {
			if put, ok := st.files[f.Path]; ok && f.Outcome == knowledge.OutcomeRefused {
				unsaved.add(put.sha)
			}
		}
		c := settle(st, res, summary)
		changes = append(changes, c)
		if head, err := s.o.Knowledge.Head(ctx, st.sp); err == nil {
			base[st.row.id] = head
		}
	}
	capChanges(summary)
	settled, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTime)
	defer cancel()
	return errors.Join(failed, s.store(settled, base, changes, nil, false))
}

func settle(st *folderState, res knowledge.ApplyResult, summary *cliworker.FilesSummary) change {
	c := change{copyID: st.row.id}
	upsert := func(rel, version string) {
		if f, ok := st.files[rel]; ok {
			c.upserts = append(c.upserts, fileRow{path: rel, version: version, sha256: f.sha, size: f.size, mtime: f.mtime})
		}
	}
	for _, fr := range res.Files {
		if fr.Outcome != knowledge.OutcomeUnchanged {
			told := cliworker.FilesChange{Space: st.sp.ID, Path: fr.Path, Outcome: string(fr.Outcome), To: fr.To, Code: string(fr.Code), SecretFindings: secretFindings(fr)}
			if res.Commit != "" && fr.Version != "" {
				told.Commit, told.Version = res.Commit, fr.Version
			}
			summary.Changes = append(summary.Changes, told)
		}
		_, put := st.files[fr.Path]
		switch fr.Outcome {
		case knowledge.OutcomeSaved, knowledge.OutcomeRestored:
			upsert(fr.Path, fr.Version)
		case knowledge.OutcomeMoved:
			c.deletes = append(c.deletes, fr.Path)
			upsert(fr.To, fr.Version)
		case knowledge.OutcomeCopied:
			held := st.manifest[fr.Path].version
			if fr.Code == apierr.CodeDocKept {
				held = fr.Version
			}
			upsert(fr.Path, held)
		case knowledge.OutcomeUnchanged:
			if put {
				upsert(fr.Path, st.manifest[fr.Path].version)
			} else {
				c.deletes = append(c.deletes, fr.Path)
			}
		case knowledge.OutcomeDeleted, knowledge.OutcomeKept:
			c.deletes = append(c.deletes, fr.Path)
		case knowledge.OutcomeRefused:
			if !put {
				c.deletes = append(c.deletes, fr.Path)
			}
		}
	}
	return c
}

func secretFindings(fr knowledge.FileResult) []secretscan.Finding {
	if fr.Outcome != knowledge.OutcomeRefused {
		return slices.Clone(fr.Secrets[:min(len(fr.Secrets), cliworker.MaxSecretFindings)])
	}
	if fr.Code != apierr.CodeUploadSecretFound {
		return nil
	}
	kind, _ := fr.Params["kind"].(string)
	line, _ := fr.Params["line"].(int)
	if kind == "" || line < 1 {
		return nil
	}
	return []secretscan.Finding{{Kind: secretscan.Kind(kind), Line: line}}
}

func (st *folderState) deletions() []string {
	var out []string
	for _, op := range st.ops {
		if op.Kind == knowledge.OpDelete {
			out = append(out, op.Path)
		}
	}
	return out
}

var errOwnerDisabled = errors.New("the owner's account is disabled; the working folder is kept")

func (s *Service) releaseLocked(ctx context.Context, t Turn, rows []*copyRow) error {
	if len(rows) == 0 {
		return nil
	}
	worker, acct, err := s.placeOfRows(ctx, t, rows)
	if err == nil {
		if err := distrustFolder(ctx, s.o.DB, t.Conversation); err != nil {
			return err
		}
		_, err = worker.FilesRemove(ctx, acct, t.Conversation)
		if errors.Is(err, cliworker.ErrBusy) {
			return errors.Join(err, s.trustAgain(ctx, rows))
		}
	}
	if err != nil && !errors.Is(err, cliworker.ErrForgotten) && !errors.Is(err, cliworker.ErrUnknownAccount) && !errors.Is(err, ErrNodeGone) {
		return err
	}
	if err := s.deleteCopies(ctx, ids(rows)...); err != nil {
		return err
	}
	s.disarm(ctx, t)
	return nil
}

func (s *Service) ReleaseSpace(ctx context.Context, space, generation int64) error {
	rs, err := s.o.DB.QueryContext(ctx, `SELECT DISTINCT conversation_id FROM cli_file_copies WHERE space_id = ? AND generation = ? ORDER BY conversation_id`, space, generation)
	if err != nil {
		return err
	}
	var conversations []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			_ = rs.Close()
			return err
		}
		conversations = append(conversations, id)
	}
	if err := errors.Join(rs.Err(), rs.Close()); err != nil {
		return err
	}
	var errs []error
	for _, id := range conversations {
		if err := s.releaseHolding(ctx, id, space, generation); err != nil {
			errs = append(errs, fmt.Errorf("conversation %d: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) releaseHolding(ctx context.Context, conversation, space, generation int64) error {
	defer s.lock(conversation)()
	rows, err := s.rows(ctx, conversation)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(rows, func(r *copyRow) bool { return r.space == space && r.generation == generation }) {
		return nil
	}
	return s.releaseSpaceFolder(ctx, conversation, space, rows)
}

func (s *Service) Release(ctx context.Context, conversation int64, save bool) error {
	defer s.lock(conversation)()
	if save {
		return s.saveAndReleaseConversation(ctx, conversation, release{within: s.releaseTimeout()})
	}
	t, ok, err := s.turnOf(ctx, conversation)
	if err != nil || !ok {
		return err
	}
	rows, err := s.rows(ctx, conversation)
	if err != nil {
		return err
	}
	return s.releaseLocked(ctx, t, rows)
}
