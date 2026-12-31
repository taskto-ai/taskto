package clifiles

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
)

type Prepared struct {
	Available     bool
	PrivateFolder string
	ReadOnly      []string
	Undelivered   []string
	Summary       cliworker.FilesSummary
}

type folderPlan struct {
	spaces  []*spacePlan
	remove  []string
	gone    []int64
	leftOut []cliworker.FilesSkip
	copyKey string
}

type spacePlan struct {
	sp       access.Space
	row      *copyRow
	head     string
	want     map[string]knowledge.Entry
	manifest map[string]fileRow
	puts     []string
	large    []string
	removes  []string
}

func (s *Service) Prepare(ctx context.Context, t Turn) Prepared {
	defer s.lock(t.Conversation)()
	p, err := s.prepare(ctx, t)
	s.noteGiven(t.Conversation, err == nil && p.Available)
	if err != nil {
		slog.WarnContext(ctx, "cli files: the working folder could not be prepared", "conversation", t.Conversation, "err", err)
		p.Summary.Unavailable = unavailableBecause(t, err)
		return Prepared{Summary: p.Summary}
	}
	if p.Available {
		p.Summary = joined(s.tell(t.Conversation), p.Summary)
	}
	return p
}

func unavailableBecause(t Turn, err error) string {
	if t.Node != 0 && (errors.Is(err, ErrNodeOffline) || errors.Is(err, ErrNodeGone) || errors.Is(err, cliworker.ErrUnreachable) || errors.Is(err, cliworker.ErrNotFound)) {
		return ReasonComputer
	}
	return ReasonFailed
}

func (s *Service) refusal(ctx context.Context, t Turn) (string, error) {
	off, err := s.o.Spaces.Disabled(ctx, t.User)
	if err != nil || off {
		return ReasonDisabled, err
	}
	others, err := s.o.Conversations.OthersCanRead(ctx, t.Conversation)
	if err != nil || others {
		return ReasonShared, err
	}
	return "", nil
}

func (s *Service) prepare(ctx context.Context, t Turn) (Prepared, error) {
	rows, err := s.rows(ctx, t.Conversation)
	if err != nil {
		return Prepared{}, err
	}
	reason, err := s.refusal(ctx, t)
	if err != nil {
		return Prepared{}, err
	}
	if reason != "" {
		saved, err := s.saveAndRelease(ctx, t, rows, release{force: reason == ReasonShared, within: s.releaseTimeout()})
		if errors.Is(err, errOwnerDisabled) {
			return Prepared{Summary: cliworker.FilesSummary{Unavailable: reason}}, nil
		}
		if saved.Unavailable != "" || slices.ContainsFunc(saved.Changes, notSaved) {
			reason = ReasonUnsaved
		}
		return Prepared{Summary: cliworker.FilesSummary{Unavailable: reason}}, err
	}
	spaces, err := s.o.Spaces.Readable(ctx, t.User, t.Workspace)
	if err != nil {
		return Prepared{}, err
	}
	if spaces, err = s.permitted(ctx, t.Workspace, spaces); err != nil {
		if rerr := s.releaseLocked(ctx, t, rows); rerr != nil {
			slog.WarnContext(ctx, "cli files: the working folder could not be removed while the agent policy is unreadable", "conversation", t.Conversation, "err", rerr)
		}
		return Prepared{}, err
	}
	if spaces, err = s.staying(ctx, spaces); err != nil {
		return Prepared{}, err
	}
	var summary cliworker.FilesSummary
	done := finished{goesOn: true}
	folderLost := func() {
		summary.Changes = append(summary.Changes, refusedLoose(done.loose)...)
		capChanges(&summary)
		done.loose, done.skipped = nil, nil
	}
	if len(rows) > 0 {
		if summary, err = s.finishLocked(ctx, t, rows, &done); err != nil {
			return Prepared{Summary: summary}, err
		}
		if summary.Unavailable != "" {
			return Prepared{Summary: summary}, nil
		}
		if rows, err = s.rows(ctx, t.Conversation); err != nil {
			return Prepared{Summary: summary}, err
		}
		if len(rows) > 0 && rows[0].node != t.Node {
			if err := s.releaseLocked(ctx, t, rows); err != nil {
				return Prepared{Summary: summary}, fmt.Errorf("moving the working folder to another place: %w", err)
			}
			folderLost()
			rows = nil
			if len(done.unsaved) > 0 {
				summary = givenUp(summary)
			}
		}
	}
	if len(rows) == 0 {
		s.trim(ctx, t)
	}
	worker, acct, err := s.placeOf(ctx, t.User, t.Workspace, t.Node)
	if err != nil {
		return Prepared{Summary: summary}, err
	}
	uploader := s.uploaderOf(worker, t)
	pl, err := s.plan(ctx, t, rows, spaces, done, uploader != nil)
	if errors.Is(err, errPurging) {
		if spaces, err = s.o.Spaces.Readable(ctx, t.User, t.Workspace); err != nil {
			return Prepared{Summary: summary}, err
		}
		if spaces, err = s.permitted(ctx, t.Workspace, spaces); err != nil {
			return Prepared{Summary: summary}, err
		}
		if spaces, err = s.staying(ctx, spaces); err != nil {
			return Prepared{Summary: summary}, err
		}
		pl, err = s.plan(ctx, t, rows, spaces, done, uploader != nil)
	}
	if err != nil {
		return Prepared{Summary: summary}, err
	}
	if pl.sendsPrivateFiles() {
		if err := s.o.Conversations.MayReadPrivateSpace(ctx, t.Conversation); err != nil {
			return Prepared{Summary: summary}, fmt.Errorf("noting that the agent gets files of the private space: %w", err)
		}
	}
	remove := s.withStray(pl.remove, done.stray)
	acct.CopyKey, acct.CopyAdopt = pl.copyKey, len(rows) > 0
	lim := s.limits()
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(s.writeTar(ctx, pw, pl.spaces)) }()
	res, err := worker.FilesPut(ctx, acct, t.Conversation, lim, remove, pr)
	_ = pr.CloseWithError(err)
	if errors.Is(err, cliworker.ErrFilesMissing) && acct.CopyAdopt {
		if err := s.forget(ctx, t.Conversation); err != nil {
			return Prepared{Summary: summary}, err
		}
		folderLost()
		return s.prepareAgain(ctx, t, summary)
	}
	if errors.Is(err, cliworker.ErrFilesForeign) {
		return Prepared{Summary: summary}, fmt.Errorf("sending the files: %w", err)
	}
	if err != nil {
		s.abandon(ctx, t, worker, acct)
		folderLost()
		return Prepared{Summary: summary}, fmt.Errorf("sending the files: %w", err)
	}
	acct.CopyAdopt = true
	for _, p := range pl.spaces {
		for _, rel := range p.large {
			sent, err := s.uploadFile(ctx, worker, uploader, acct, t.Conversation, p, rel)
			if errors.Is(err, errUploadsUnsupported) {
				s.abandon(ctx, t, worker, acct)
				folderLost()
				s.markNoUploads(t.Node)
				return s.prepareAgain(ctx, t, summary)
			}
			if err != nil {
				s.abandon(ctx, t, worker, acct)
				folderLost()
				return Prepared{Summary: summary}, fmt.Errorf("sending a large file: %w", err)
			}
			res.Written = append(res.Written, sent)
		}
	}
	if err := s.record(ctx, pl, res); err != nil {
		s.abandon(ctx, t, worker, acct)
		folderLost()
		return Prepared{Summary: summary}, fmt.Errorf("recording the files: %w", err)
	}
	summary.LeftOut = pl.leftOut
	s.arm(ctx, t)
	return Prepared{Available: true, PrivateFolder: pl.privateFolder(), ReadOnly: pl.readOnly(), Undelivered: done.loose, Summary: summary}, nil
}

func (pl folderPlan) readOnly() []string {
	var out []string
	for _, p := range pl.spaces {
		if !p.sp.Access.Allows(access.Write) {
			out = append(out, p.row.folder)
		}
	}
	return out
}

func (pl folderPlan) sendsPrivateFiles() bool {
	return slices.ContainsFunc(pl.spaces, func(p *spacePlan) bool { return p.sp.Kind == access.Private && len(p.want) > 0 })
}

func (pl folderPlan) privateFolder() string {
	for _, p := range pl.spaces {
		if p.sp.Kind == access.Private {
			return p.row.folder
		}
	}
	return ""
}

func (s *Service) prepareAgain(ctx context.Context, t Turn, saved cliworker.FilesSummary) (Prepared, error) {
	p, err := s.prepare(ctx, t)
	p.Summary = joined(saved, p.Summary)
	return p, err
}

func (s *Service) abandon(ctx context.Context, t Turn, worker Worker, acct cliowner.Account) {
	if _, err := worker.FilesRemove(ctx, acct, t.Conversation); err != nil {
		slog.WarnContext(ctx, "cli files: a half-written working folder could not be removed", "conversation", t.Conversation, "err", err)
		return
	}
	if err := s.forget(ctx, t.Conversation); err != nil {
		slog.WarnContext(ctx, "cli files: rows of a removed working folder were kept", "conversation", t.Conversation, "err", err)
	}
}

func (s *Service) forget(ctx context.Context, conversation int64) error {
	rows, err := s.rows(ctx, conversation)
	if err != nil {
		return err
	}
	return s.deleteCopies(ctx, ids(rows)...)
}

func (s *Service) trim(ctx context.Context, t Turn) {
	others, err := s.oldestElsewhere(ctx, t.User, t.Conversation)
	if err != nil {
		slog.WarnContext(ctx, "cli files: the person's working folders could not be counted", "user", t.User, "err", err)
		return
	}
	over := len(others) - s.o.MaxFolders + 1
	trying, cancel := context.WithTimeout(ctx, s.releaseTimeout())
	defer cancel()
	inUse := 0
	var unsaved []int64
	for _, id := range others {
		if over <= 0 {
			return
		}
		err := s.trimOne(trying, id, false)
		switch {
		case err == nil:
			over--
		case errors.Is(err, errUnsaved):
			unsaved = append(unsaved, id)
		default:
			inUse++
		}
	}
	for _, id := range unsaved[:min(max(over-inUse, 0), len(unsaved))] {
		_ = s.trimOne(ctx, id, true)
	}
}

func (s *Service) trimOne(ctx context.Context, conversation int64, force bool) error {
	m := s.mutex(conversation)
	if !m.TryLock() {
		return cliworker.ErrBusy
	}
	defer m.Unlock()
	u, ok, err := s.use(ctx, conversation)
	if err != nil || !ok {
		return err
	}
	if s.wasGiven(conversation) && s.o.Now().Sub(u.last) < startTime {
		return cliworker.ErrBusy
	}
	err = s.saveAndReleaseConversation(ctx, conversation, release{force: force, idle: true, within: s.releaseTimeout()})
	if err != nil {
		slog.WarnContext(ctx, "cli files: the oldest working folder could not be removed", "conversation", conversation, "err", err)
	}
	return err
}

func (s *Service) plan(ctx context.Context, t Turn, rows []*copyRow, spaces []access.Space, done finished, uploads bool) (folderPlan, error) {
	byID := map[int64]access.Space{}
	for _, sp := range spaces {
		byID[sp.ID] = sp
	}
	live := map[int64]*copyRow{}
	taken := done.occupied()
	replaced := map[int64]string{}
	var remove []string
	var drop, gone []int64
	for _, r := range rows {
		taken[strings.ToLower(r.folder)] = true
		sp, ok := byID[r.space]
		if ok && sp.Generation == r.generation && r.ready {
			live[r.space] = r
			continue
		}
		remove = append(remove, r.folder)
		if ok {
			replaced[r.space] = r.folder
			drop = append(drop, r.id)
		} else {
			gone = append(gone, r.id)
		}
	}
	lim := s.limits()
	spent := removalCost(remove)
	var plans, fresh []*spacePlan
	var leftOut []cliworker.FilesSkip
	var files int
	var bytes, largeBytes int64
	uploadMax, above := s.uploadMax(), s.uploadAbove()
	for _, sp := range spaces {
		p := &spacePlan{sp: sp, want: map[string]knowledge.Entry{}, manifest: map[string]fileRow{}}
		var err error
		if p.head, err = s.o.Knowledge.Head(ctx, sp); err != nil {
			return folderPlan{}, err
		}
		if p.row = live[sp.ID]; p.row != nil {
			if p.manifest, err = s.manifest(ctx, p.row.id); err != nil {
				return folderPlan{}, err
			}
		}
		entries, err := s.listAll(ctx, sp, p.head)
		if err != nil {
			return folderPlan{}, err
		}
		folder := ""
		var keep map[string]bool
		if p.row != nil {
			folder, keep = p.row.folder, done.unsaved[sp.ID]
		} else {
			if folder = replaced[sp.ID]; folder == "" {
				folder = folderFor(sp, taken)
				remove = append(remove, folder)
				spent += removalCost([]string{folder})
			}
			p.row = &copyRow{space: sp.ID, generation: sp.Generation, folder: folder}
		}
		for _, e := range entries {
			reason := ""
			large := uploads && e.Size > above
			switch {
			case cliworker.CheckFilesPath(joinPath(folder, e.Path)) != nil:
				reason = string(cliworker.SkipBadName)
			case large && e.Size > uploadMax, !large && e.Size > lim.File:
				reason = string(cliworker.SkipTooLarge)
			case files+1 > lim.Files:
				reason = string(cliworker.SkipOverCount)
			case large && largeBytes+e.Size > MaxUploadTotal, !large && bytes+e.Size > lim.Bytes:
				reason = string(cliworker.SkipOverTotal)
			}
			if reason != "" {
				if len(leftOut) < maxLeftOut {
					leftOut = append(leftOut, cliworker.FilesSkip{Space: sp.ID, Path: e.Path, Reason: reason})
				}
				continue
			}
			files++
			if large {
				largeBytes += e.Size
			} else {
				bytes += e.Size
			}
			p.want[e.Path] = e
			if m, ok := p.manifest[e.Path]; !keep[e.Path] && (!ok || m.version != e.Version) {
				p.puts = append(p.puts, e.Path)
			}
		}
		var removed []string
		for rel := range p.manifest {
			if _, ok := p.want[rel]; !ok && !keep[rel] {
				p.removes = append(p.removes, rel)
				removed = append(removed, joinPath(folder, rel))
			}
		}
		slices.Sort(p.removes)
		if cost := removalCost(removed); len(removed) > 0 && spent+cost > s.o.RemovalBudget {
			remove = append(remove, folder)
			spent += removalCost([]string{folder})
			p.removes = slices.Sorted(maps.Keys(p.manifest))
			p.puts = slices.Sorted(maps.Keys(p.want))
			p.splitLarge(uploads, above)
		} else {
			p.splitLarge(uploads, above)
			for _, rel := range p.large {
				if _, there := p.manifest[rel]; there {
					removed = append(removed, joinPath(folder, rel))
				}
			}
			remove = append(remove, removed...)
			spent += removalCost(removed)
			slices.Sort(p.puts)
		}
		if live[sp.ID] == nil {
			fresh = append(fresh, p)
		}
		plans = append(plans, p)
	}
	copyKey, err := s.beginSend(ctx, t, drop, fresh)
	if err != nil {
		return folderPlan{}, err
	}
	return folderPlan{spaces: plans, remove: remove, gone: gone, leftOut: leftOut, copyKey: copyKey}, nil
}

func (p *spacePlan) splitLarge(uploads bool, above int64) {
	p.large = nil
	if !uploads {
		return
	}
	var small []string
	for _, rel := range p.puts {
		if p.want[rel].Size > above {
			p.large = append(p.large, rel)
		} else {
			small = append(small, rel)
		}
	}
	p.puts = small
	slices.Sort(p.large)
}

func (s *Service) withStray(remove, stray []string) []string {
	spent := removalCost(remove)
	for _, p := range slices.Sorted(slices.Values(stray)) {
		cost := removalCost([]string{p})
		if spent+cost > s.o.RemovalBudget {
			break
		}
		remove = append(remove, p)
		spent += cost
	}
	return remove
}

func nativeSkill(name string) bool {
	path := "/" + strings.ToLower(name) + "/"
	return strings.Contains(path, "/.agents/skills/") || strings.Contains(path, "/.claude/skills/")
}

func (s *Service) listAll(ctx context.Context, sp access.Space, head string) ([]knowledge.Entry, error) {
	marks, err := agentprivate.Load(ctx, s.o.DB, sp)
	if err != nil {
		return nil, err
	}
	ctx = knowledge.WithHidden(knowledge.WikiContext(marks.Context(ctx), sp), nativeSkill)
	var out []knowledge.Entry
	after := ""
	for {
		page, err := s.o.Knowledge.ListAt(ctx, sp, head, "", after, listPage)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Docs...)
		if page.Next == "" {
			return out, nil
		}
		after = page.Next
	}
}

func (s *Service) writeTar(ctx context.Context, w io.Writer, plans []*spacePlan) error {
	tw := tar.NewWriter(w)
	for _, p := range plans {
		for _, rel := range p.puts {
			if err := s.writeFile(ctx, tw, p, rel); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

func (s *Service) writeFile(ctx context.Context, tw *tar.Writer, p *spacePlan, rel string) error {
	entry, rc, err := s.o.Knowledge.Stream(ctx, p.sp, rel, p.head)
	if err != nil {
		return err
	}
	defer rc.Close()
	hdr := &tar.Header{Name: "f/" + joinPath(p.row.folder, rel), Typeflag: tar.TypeReg, Size: entry.Size, Mode: 0o600}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	n, err := io.Copy(tw, io.LimitReader(rc, entry.Size))
	if err == nil && n != entry.Size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

func (s *Service) record(ctx context.Context, pl folderPlan, res cliworker.PutResult) error {
	byFolder := map[string]*spacePlan{}
	changes := map[int64]*change{}
	base := map[int64]string{}
	var order []int64
	for _, p := range pl.spaces {
		byFolder[p.row.folder] = p
		changes[p.row.id] = &change{copyID: p.row.id, deletes: p.removes}
		base[p.row.id] = p.head
		order = append(order, p.row.id)
	}
	for _, w := range res.Written {
		folder, rel, ok := splitFolder(w.Path)
		p := byFolder[folder]
		if !ok || p == nil {
			continue
		}
		e, wanted := p.want[rel]
		if !wanted {
			continue
		}
		c := changes[p.row.id]
		c.upserts = append(c.upserts, fileRow{path: rel, version: e.Version, sha256: w.SHA256, size: w.Size, mtime: w.MTime})
	}
	var all []change
	for _, id := range order {
		all = append(all, *changes[id])
	}
	return s.store(ctx, base, all, pl.gone, true)
}

func removalCost(paths []string) int {
	n := 0
	for _, p := range paths {
		b, _ := json.Marshal(p)
		n += len(b) + 1
	}
	return n
}
