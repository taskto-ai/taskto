package export

import (
	"context"

	"taskto.ai/taskto/internal/memory"
)

func (ex *run) memory(ctx context.Context) error {
	kept, err := memory.New(ex.svc.db).Get(ctx, memory.Person{Workspace: ex.ws.WorkspaceID, User: ex.user.ID})
	if err != nil || (!kept.Enabled && len(kept.Notes) == 0) {
		return err
	}
	if err := ex.check(ctx, place{}); err != nil {
		return err
	}
	if err := ex.json(ex.names.claim("memory.json"), kept); err != nil {
		return err
	}
	ex.mf.Counts["memory_notes"] += len(kept.Notes)
	return nil
}
