package conversations

import (
	"context"
	"errors"
	"testing"
	"time"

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

func TestAToolCallOfATurnStartedBeforeTheRequestIsRefusedWhileTheWorkspaceIsSuspended(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	c := owner.create(workspace, nil)
	if _, err := PrincipalOf(t.Context(), e.db, c.ID); err != nil {
		t.Fatalf("before the request: %v", err)
	}
	suspend(t, e, workspace)
	if _, err := PrincipalOf(t.Context(), e.db, c.ID); !errors.Is(err, ErrInactive) {
		t.Fatalf("PrincipalOf while suspended = %v, want ErrInactive", err)
	}
	if _, err := PrivatePrincipalOf(t.Context(), e.db, c.ID); !errors.Is(err, ErrInactive) {
		t.Fatalf("PrivatePrincipalOf while suspended = %v, want ErrInactive", err)
	}
	if owns, err := Owns(t.Context(), e.db, workspace, owner.id, c.ID); err != nil || owns {
		t.Fatalf("Owns while suspended = %v, %v", owns, err)
	}
	if _, err := e.svc.reach(t.Context(), workspace, owner.id, c.ID); !errors.Is(err, errNotFound) {
		t.Fatalf("reach for the owner while suspended = %v, want errNotFound", err)
	}
	if _, err := e.db.Exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	if _, err := PrincipalOf(t.Context(), e.db, c.ID); err != nil {
		t.Fatalf("after the cancel: %v", err)
	}
	if _, err := e.svc.reach(t.Context(), workspace, owner.id, c.ID); err != nil {
		t.Fatalf("reach after the cancel: %v", err)
	}
}

func TestAnOpenStreamOfTheOwnerEndsWhenTheWorkspaceIsSuspended(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	e.svc.heartbeat = 20 * time.Millisecond
	s := owner.openEvents(srv, ws, conv.ID)
	w := e.rt.watch(t, 0)
	if got := s.next(); got.comment != "heartbeat" {
		t.Fatalf("event = %+v, want a heartbeat", got)
	}
	suspend(t, e, ws)
	for {
		got := s.next()
		if got.comment == "heartbeat" {
			continue
		}
		if got.data != interruptedLine {
			t.Fatalf("event = %+v, want the end", got)
		}
		break
	}
	waitFor(t, "the watch to close", w.isClosed)
}

func TestEndWorkspaceStreamsEndsEveryStreamOfThatWorkspaceAtOnce(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	e.svc.heartbeat = time.Hour
	s := owner.openEvents(srv, ws, conv.ID)
	w := e.rt.watch(t, 0)
	e.svc.EndWorkspaceStreams(ws + 1)
	time.Sleep(100 * time.Millisecond)
	if w.isClosed() {
		t.Fatal("another workspace's request ended the stream")
	}
	e.svc.EndWorkspaceStreams(ws)
	waitFor(t, "the watch to close", w.isClosed)
	for {
		if _, err := s.read(); err != nil {
			break
		}
	}
}

func TestAStartThatWasAdmittedIsRefusedWhenTheWorkspaceIsSuspendedBeforeItIsSent(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:62", RoutineID: 1}}
	started, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.activeMember(context.Background(), e.db, workspace, owner.id); err != nil {
		t.Fatalf("activeMember before the request: %v", err)
	}
	if err := e.svc.stillEligible(context.Background(), e.db, st, started.Conversation); err != nil {
		t.Fatalf("stillEligible before the request: %v", err)
	}
	suspend(t, e, workspace)
	if err := e.svc.stillEligible(context.Background(), e.db, st, started.Conversation); !errors.Is(err, access.ErrDisabled) || errors.Is(err, ErrNotMember) {
		t.Fatalf("stillEligible while suspended = %v, want an ErrDisabled", err)
	}
	if err := e.svc.activeMember(context.Background(), e.db, workspace, owner.id); !errors.Is(err, access.ErrDisabled) {
		t.Fatalf("activeMember while suspended = %v, want an ErrDisabled", err)
	}
}

func TestASendForTheOwnerOfASuspendedWorkspaceFindsNoCaller(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	if _, _, err := e.svc.callerOf(context.Background(), owner.id, workspace); err != nil {
		t.Fatalf("callerOf before the request: %v", err)
	}
	suspend(t, e, workspace)
	if _, _, err := e.svc.callerOf(context.Background(), owner.id, workspace); !errors.Is(err, errNotFound) {
		t.Fatalf("callerOf while suspended = %v, want errNotFound", err)
	}
}
