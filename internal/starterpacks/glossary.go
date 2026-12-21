package starterpacks

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/suspension"
)

const (
	GlossaryMessage = "Add the starter glossary"
	maxGlossaryRead = 1 << 20
)

type itemWrite struct {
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

type orphan struct {
	id     int64
	pack   string
	locale string
}

func (s *Service) orphans(ctx context.Context, tx *sql.Tx, workspace int64) ([]orphan, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, pack_id, locale FROM starter_pack_applications WHERE workspace_id = ? AND state = 'running' ORDER BY id`, workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []orphan
	for rows.Next() {
		var o orphan
		if err := rows.Scan(&o.id, &o.pack, &o.locale); err != nil {
			return nil, err
		}
		if !s.running[o.id] {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func adoptable(orphans []orphan, pack, locale string) bool {
	for _, o := range orphans {
		if o.pack == pack && o.locale == locale {
			return true
		}
	}
	return false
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

func (s *Service) mayStillWrite(ctx context.Context, caller, workspace int64) (Reason, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	role, member, err := auth.MemberRole(ctx, tx, workspace, caller)
	if err != nil {
		return "", err
	}
	if !member || role != auth.RoleAdmin {
		return ReasonNotWritable, nil
	}
	closing, err := suspension.Is(ctx, tx, workspace)
	if err != nil {
		return "", err
	}
	if closing {
		return ReasonWorkspaceClosing, nil
	}
	return "", nil
}

func (s *Service) writeGlossary(ctx context.Context, caller, workspace int64, w itemWrite, adopt bool) ItemResult {
	out := ItemResult{Key: w.item.Key, Kind: KindGlossary, State: StateRefused, Reason: ReasonNotWritable}
	reason, err := s.mayStillWrite(ctx, caller, workspace)
	if err != nil {
		return refuse(out, err)
	}
	if reason != "" {
		out.Reason = reason
		return out
	}
	sp, err := s.access.Check(ctx, caller, w.space.object)
	if errors.Is(err, access.ErrNotFound) {
		return out
	}
	if err != nil {
		return refuse(out, err)
	}
	if sp.WorkspaceID != workspace || sp.Kind != access.Shared || sp.Generation != w.space.generation.Int64 || sp.ArchivedAt != nil || !sp.Access.Allows(access.Write) {
		return out
	}
	var by knowledge.Author
	if err := s.db.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, caller).Scan(&by.Name, &by.Email); err != nil {
		return refuse(out, err)
	}
	res, err := s.docs.Put(ctx, sp, GlossaryFile, []byte(w.item.Body), "", by, GlossaryMessage)
	switch {
	case err == nil:
		out.State, out.Reason, out.SecretFindings = StateCreated, "", res.SecretFindings
		return out
	case errors.Is(err, knowledge.ErrConflict):
		same, err := sameText(ctx, s.docs, sp, w.item.Body)
		if err != nil {
			return refuse(out, err)
		}
		out.State, out.Reason = StateSkippedExists, ""
		if same && adopt {
			out.State = StateAdopted
		}
		return out
	}
	return refuse(out, err)
}

func refuse(out ItemResult, err error) ItemResult {
	out.State = StateRefused
	switch {
	case errors.Is(err, quota.ErrExceeded):
		out.Reason = ReasonQuota
	case errors.Is(err, access.ErrSuspended):
		out.Reason = ReasonWorkspaceClosing
	case errors.Is(err, knowledge.ErrReadOnly), errors.Is(err, access.ErrNotFound):
		out.Reason = ReasonNotWritable
	case errors.Is(err, knowledge.ErrSecretFound), errors.Is(err, knowledge.ErrTooLarge), errors.Is(err, knowledge.ErrRepoFull), errors.Is(err, knowledge.ErrInvalid):
		out.Reason = ReasonWriteRefused
	default:
		out.Reason = ReasonWriteFailed
	}
	out.Code = refusalCode(err)
	return out
}

func refusalCode(err error) apierr.Code {
	if refusal, ok := quota.AsAPI(err); ok {
		return refusal.Code
	}
	switch {
	case errors.Is(err, access.ErrDisabled):
		return ""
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
	return ""
}

func (s *Service) settle(ctx context.Context, caller, workspace, application int64, writes []itemWrite, result *Result) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	pack := result.PackID
	for _, w := range writes {
		it := &result.Items[w.at]
		if w.item.Kind == KindSkill || it.State != StateCreated && it.State != StateAdopted {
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
	if err := s.finish(ctx, tx, application, caller, workspace, result); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) endOrphans(ctx context.Context, tx *sql.Tx, workspace int64, orphans []orphan) error {
	for _, o := range orphans {
		if err := s.endOrphan(ctx, tx, workspace, o.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) endOrphan(ctx context.Context, tx *sql.Tx, workspace, id int64) error {
	var pack, locale string
	var version, spaces, boards, skillCount, appCount int
	var by sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT pack_id, pack_version, locale, applied_by, spaces, boards FROM starter_pack_applications
		WHERE id = ? AND workspace_id = ? AND state = 'running'`, id, workspace).Scan(&pack, &version, &locale, &by, &spaces, &boards)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM starter_pack_items WHERE application_id = ? AND kind = 'skill'`, id).Scan(&skillCount); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM starter_pack_items WHERE application_id = ? AND kind = 'app'`, id).Scan(&appCount); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE starter_pack_applications SET state = 'finished', finished_at = ?, skills = ?, apps = ? WHERE id = ?`, s.now().UTC().Format(timeFormat), skillCount, appCount, id); err != nil {
		return err
	}
	if spaces+boards+skillCount+appCount == 0 {
		return nil
	}
	return audit.Record(audit.WithActor(ctx, by.Int64), tx, audit.Event{Workspace: workspace, Actor: by.Int64, Action: audit.StarterPackApplied,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: audit.Details{
			"pack": pack, "pack_version": version, "locale": locale,
			"created": spaces + boards + skillCount + appCount, "applied_before": 0, "skipped": 0, "refused": 0,
		}})
}
