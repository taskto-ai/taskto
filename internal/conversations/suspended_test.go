package conversations

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func suspend(t *testing.T, e *env, workspace int64) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE workspaces SET is_setup = 0 WHERE id = ?`, workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, workspace); err != nil {
		t.Fatal(err)
	}
}

func TestASuspendedWorkspacesStartWaitsAndRunsOnceTheRequestIsCancelled(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	suspend(t, e, workspace)
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:61", RoutineID: 1}}
	if _, err := e.svc.Start(context.Background(), st); !errors.Is(err, access.ErrDisabled) || errors.Is(err, ErrNotMember) {
		t.Fatalf("Start in a suspended workspace = %v, want an ErrDisabled", err)
	}
	if len(e.rt.created) != 0 {
		t.Fatalf("a suspended workspace reached the agent runtime: %v", e.rt.created)
	}
	if _, err := e.db.Exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Start(context.Background(), st); err != nil {
		t.Fatalf("Start after the cancel = %v", err)
	}
}
