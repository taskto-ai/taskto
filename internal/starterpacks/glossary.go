package starterpacks

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
)

const (
	GlossaryMessage = "Add the starter glossary"
	maxGlossaryRead = 1 << 20
)

type glossaryWrite struct {
	at    int
	item  Item
	space ledgerEntry
}

func glossarySpace(workspace int64, e ledgerEntry) access.Space {
	return access.Space{ID: e.object, WorkspaceID: workspace, Kind: access.Shared, Generation: e.generation.Int64, Access: access.Read}
}

func (s *Service) hold(application int64, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.running[application] = true
		return
	}
	delete(s.running, application)
}

func (s *Service) orphans(ctx context.Context, tx *sql.Tx, workspace int64, pack, locale string) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM starter_pack_applications WHERE workspace_id = ? AND pack_id = ? AND locale = ? AND state = 'running' ORDER BY id`,
		workspace, pack, locale)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if !s.running[id] {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func sameText(ctx context.Context, docs Docs, sp access.Space, body string) (bool, error) {
	doc, err := docs.ReadText(ctx, sp, GlossaryFile, "", maxGlossaryRead)
	if errors.Is(err, knowledge.ErrNotFound) || errors.Is(err, knowledge.ErrInvalid) || errors.Is(err, access.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return string(doc.Content) == body, nil
}

func (s *Service) writeGlossary(ctx context.Context, caller, workspace int64, w glossaryWrite, orphans []int64) (ItemResult, error) {
	out := ItemResult{Key: w.item.Key, Kind: KindGlossary, State: StateRefused, Reason: ReasonNotWritable}
	sp, err := s.access.Check(ctx, caller, w.space.object)
	if errors.Is(err, access.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if sp.WorkspaceID != workspace || sp.Kind != access.Shared || sp.Generation != w.space.generation.Int64 || sp.ArchivedAt != nil || !sp.Access.Allows(access.Write) {
		return out, nil
	}
	var by knowledge.Author
	if err := s.db.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, caller).Scan(&by.Name, &by.Email); err != nil {
		return out, err
	}
	out.State, out.Reason = StateCreated, ""
	_, err = s.docs.Put(ctx, sp, GlossaryFile, []byte(w.item.Body), "", by, GlossaryMessage)
	switch {
	case err == nil:
		return out, nil
	case errors.Is(err, knowledge.ErrConflict):
		same, err := sameText(ctx, s.docs, sp, w.item.Body)
		if err != nil {
			return out, err
		}
		out.State = StateSkippedExists
		if same && len(orphans) > 0 {
			out.State = StateAdopted
		}
		return out, nil
	}
	return refused(out, err)
}

func refused(out ItemResult, err error) (ItemResult, error) {
	if errors.Is(err, quota.ErrUnavailable) {
		return out, err
	}
	out.State = StateRefused
	switch {
	case errors.Is(err, quota.ErrExceeded):
		out.Reason = ReasonQuota
	case errors.Is(err, knowledge.ErrReadOnly), errors.Is(err, access.ErrNotFound):
		out.Reason = ReasonNotWritable
	case errors.Is(err, knowledge.ErrSecretFound), errors.Is(err, knowledge.ErrTooLarge), errors.Is(err, knowledge.ErrRepoFull), errors.Is(err, knowledge.ErrInvalid):
		out.Reason = ReasonWriteRefused
	default:
		return out, err
	}
	out.Code = refusalCode(err)
	return out, nil
}

func refusalCode(err error) apierr.Code {
	if refusal, ok := quota.AsAPI(err); ok {
		return refusal.Code
	}
	switch {
	case errors.Is(err, knowledge.ErrSecretFound):
		return apierr.CodeUploadSecretFound
	case errors.Is(err, knowledge.ErrTooLarge):
		return apierr.CodeFileTooLarge
	case errors.Is(err, knowledge.ErrRepoFull):
		return apierr.CodeKnowledgeFull
	case errors.Is(err, knowledge.ErrReadOnly):
		return apierr.CodeSpaceReadOnly
	case errors.Is(err, access.ErrNotFound):
		return apierr.CodeSpaceNotFound
	}
	return apierr.CodeBadRequest
}

func (s *Service) settle(ctx context.Context, caller, workspace, application int64, writes []glossaryWrite, orphans []int64, result *Result) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	pack := result.PackID
	for _, w := range writes {
		it := &result.Items[w.at]
		if it.State != StateCreated && it.State != StateAdopted {
			continue
		}
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM starter_pack_items WHERE workspace_id = ? AND pack_id = ? AND item_key = ?)`,
			workspace, pack, it.Key).Scan(&held); err != nil {
			return err
		}
		if held {
			it.State = StateApplied
			continue
		}
		entry := ledgerEntry{kind: KindGlossary, object: w.space.object, generation: w.space.generation}
		if err := insertItem(ctx, tx, workspace, pack, it.Key, application, entry, s.now()); err != nil {
			return err
		}
	}
	for _, id := range orphans {
		if err := s.endOrphan(ctx, tx, workspace, id); err != nil {
			return err
		}
	}
	if err := s.finish(ctx, tx, application, caller, workspace, result); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) endOrphan(ctx context.Context, tx *sql.Tx, workspace, id int64) error {
	var pack, locale string
	var version, spaces, boards int
	var by sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT pack_id, pack_version, locale, applied_by, spaces, boards FROM starter_pack_applications
		WHERE id = ? AND workspace_id = ? AND state = 'running'`, id, workspace).Scan(&pack, &version, &locale, &by, &spaces, &boards)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE starter_pack_applications SET state = 'finished', finished_at = ? WHERE id = ?`, s.now().UTC().Format(timeFormat), id); err != nil {
		return err
	}
	if spaces+boards == 0 {
		return nil
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: by.Int64, Action: audit.StarterPackApplied,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: audit.Details{
			"pack": pack, "pack_version": version, "locale": locale,
			"created": spaces + boards, "applied_before": 0, "skipped": 0, "refused": 0,
		}})
}
