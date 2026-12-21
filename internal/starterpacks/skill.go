package starterpacks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/skills"
	"taskto.ai/taskto/internal/suspension"
)

func skillOrigin(pack string, version int) string {
	return fmt.Sprintf("pack:%s@%d", pack, version)
}

func (s *Service) writeSkill(ctx context.Context, caller, workspace, application int64, pack string, version int, w itemWrite) ItemResult {
	out := ItemResult{Key: w.item.Key, Kind: KindSkill, State: StateRefused, Reason: ReasonNotWritable}
	reason, err := s.mayStillWrite(ctx, caller, workspace)
	if err != nil {
		return refuse(out, err)
	}
	if reason != "" {
		out.Reason = reason
		return out
	}
	disabled := false
	in := skills.Input{Name: w.item.Name, Title: w.item.Title, Description: w.item.Description, Body: w.item.Body, Enabled: &disabled, Origin: skillOrigin(pack, version)}
	owner := skills.Owner{Scope: skills.ScopeWorkspace, WorkspaceID: workspace}
	_, err = s.skills.CreateAnd(ctx, owner, caller, in, func(tx *sql.Tx, sk skills.Skill) error {
		closing, err := suspension.Is(ctx, tx, workspace)
		if err != nil {
			return err
		}
		if closing {
			return access.ErrSuspended
		}
		entry := ledgerEntry{kind: KindSkill, object: sk.ID}
		if err := insertItem(ctx, tx, workspace, pack, w.item.Key, application, entry, s.now()); err != nil {
			return err
		}
		if s.afterSkill != nil {
			return s.afterSkill(w.item)
		}
		return nil
	})
	if err == nil {
		out.State, out.Reason = StateCreated, ""
		return out
	}
	return s.skillRefusal(ctx, out, workspace, pack, w.item.Key, err)
}

func (s *Service) skillRefusal(ctx context.Context, out ItemResult, workspace int64, pack, key string, err error) ItemResult {
	var refusal *apierr.Error
	if errors.As(err, &refusal) {
		switch refusal.Code {
		case apierr.CodeSkillNameTaken:
			out.State, out.Reason = StateSkippedExists, ""
			return out
		case apierr.CodeTooManySkills:
			out.Reason, out.Code = ReasonLimit, refusal.Code
			return out
		case apierr.CodeAdminOnly, apierr.CodeWorkspaceNotFound:
			return out
		}
	}
	var held bool
	if s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM starter_pack_items WHERE workspace_id = ? AND pack_id = ? AND item_key = ?)`,
		workspace, pack, key).Scan(&held) == nil && held {
		out.State, out.Reason = StateApplied, ""
		return out
	}
	out = refuse(out, err)
	if refusal != nil && out.Code == "" {
		out.Code = refusal.Code
		if refusal.Status < 500 {
			out.Reason = ReasonWriteRefused
		}
	}
	return out
}
