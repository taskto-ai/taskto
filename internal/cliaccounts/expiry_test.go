//go:build unix

package cliaccounts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/knowledge"
)

const expiryUUID = "12345678-1234-4321-9abc-123456789abc"

func (e *turnEnv) expirySQL(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(query, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *turnEnv) expiryCount(want int) {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow("SELECT count(*) FROM cli_expiry").Scan(&n); err != nil || n != want {
		e.t.Fatalf("want %d expiry jobs, got %d, %v", want, n, err)
	}
}

func (e *turnEnv) expireConversation(id int64) {
	e.t.Helper()
	e.expirySQL("UPDATE conversations SET trashed_at=1,purge_retry_at=2 WHERE id=?", id)
	e.expirySQL("DELETE FROM conversations WHERE id=?", id)
}

func fixtureSession(t *testing.T, config, cwd, id string) string {
	t.Helper()
	dir := filepath.Join(config, "projects", "test-project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	body := fmt.Sprintf("{\"type\":\"file-history-snapshot\"}\n"+`{"type":"user","cwd":%q,"sessionId":%q,"message":"omitted"}`, cwd, id)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertExpired(t *testing.T, path string, gone bool) {
	t.Helper()
	_, err := os.Stat(path)
	if gone && !errors.Is(err, os.ErrNotExist) || !gone && err != nil {
		t.Fatalf("%s gone=%t, stat error %v", path, gone, err)
	}
}

func TestExpiryRetriesAnOfflineComputerAfterRestartWithTheOriginalPlacement(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	a := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	id := e.conversation(e.owner)
	files := clifiles.New(clifiles.Options{DB: e.db, Spaces: access.New(e.db, nil), Knowledge: knowledge.New(t.TempDir(), knowledge.Options{}), Conversations: notShared{}, Nodes: e.svc.NodeFiles(), Policy: agentpolicy.New(e.db), Account: e.svc.Account})
	t.Cleanup(files.Close)
	ctx := t.Context()
	if !files.Prepare(ctx, clifiles.Turn{Conversation: id, User: e.owner.id, Workspace: e.ws, Node: n.id}).Available {
		t.Fatal("no managed copy")
	}
	dir := n.filesDir(t, id)
	copyPath := filepath.Join(dir, "test.md")
	keep := filepath.Join(filepath.Dir(dir), "my-document")
	for _, p := range []string{keep, copyPath} {
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.useSession(ctx, id, a.pin(), expiryUUID); err != nil {
		t.Fatal(err)
	}
	session := fixtureSession(t, n.dirs[cliworker.Claude].Config(cliworker.Claude), filepath.Dir(dir), expiryUUID)
	e.expirySQL("UPDATE conversations SET trashed_at=1 WHERE id=?", id)
	e.expiryCount(0)
	e.expirySQL("UPDATE conversations SET trashed_at=NULL WHERE id=?", id)
	e.expiryCount(0)
	e.expireConversation(id)
	e.expiryCount(2)
	e.link().drop(n.id)
	now := time.Now()
	if err := e.svc.SweepExpired(ctx, now); err == nil {
		t.Fatal("offline jobs acknowledged")
	}
	e.expiryCount(2)
	restarted := New(e.db, LocalUnsafe, LocalWorker(e.worker))
	defer restarted.Close()
	restarted.SetNodes(e.link())
	e.link().set(n.id, n.remote())
	if err := restarted.SweepExpired(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	e.expiryCount(2)
	e.expirySQL("DELETE FROM node_workspaces WHERE node_id=?", n.id)
	if err := restarted.SweepExpired(ctx, now.Add(time.Hour)); err == nil {
		t.Fatal("lost grant accepted")
	}
	assertExpired(t, copyPath, false)
	assertExpired(t, session, false)
	e.expirySQL("INSERT INTO node_workspaces(node_id,user_id,workspace_id) VALUES(?,?,?)", n.id, n.user, e.ws)
	if err := restarted.SweepExpired(ctx, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.expiryCount(0)
	assertExpired(t, dir, true)
	assertExpired(t, session, true)
	assertExpired(t, keep, false)
	if got := n.count("POST", fmt.Sprintf("/files/%d/%d/expire", n.user, id)); got != 2 {
		t.Fatalf("attempts reaching node: %d", got)
	}
}

func TestExpiryRetainsOverwrittenSessionsAndSkipsAmbiguousOrReassignedOnes(t *testing.T) {
	e := newTurnEnv(t)
	ctx := t.Context()
	if err := e.svc.ReconcileForgotten(ctx); err != nil {
		t.Fatal(err)
	}
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	a := e.rowOf(e.owner.id, cliworker.Claude, 1)
	d := e.dirs(e.owner.id)
	config := d.Config(cliworker.Claude)
	id, other := e.conversation(e.owner), e.conversation(e.owner)
	var paths []string
	for i := range 4 {
		session := fmt.Sprintf("%d%s", i, expiryUUID[1:])
		if err := e.svc.useSession(ctx, id, a.pin(), session); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, fixtureSession(t, config, d.Conversation(id), session))
		if i == 1 {
			if err := e.svc.useSession(ctx, other, a.pin(), session); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.expireConversation(id)
	e.expiryCount(3)
	if err := e.svc.useSession(ctx, other, a.pin(), "2"+expiryUUID[1:]); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SweepExpired(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.expiryCount(0)
	for i, p := range paths {
		assertExpired(t, p, i == 0 || i == 3)
	}
	e.expireConversation(other)
	e.expirySQL("DELETE FROM cli_accounts WHERE id=?", a.id)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	if err := e.svc.SweepExpired(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.expiryCount(0)
	assertExpired(t, paths[1], false)
	assertExpired(t, paths[2], false)
}

func TestExpiryClaimIsBoundedAndNeverUsesARecycledOwner(t *testing.T) {
	e := newTurnEnv(t)
	for i := range 33 {
		e.expirySQL(`INSERT INTO cli_expiry(conversation_id,user_id,identity,workspace_id,copy_key) VALUES(?,?,?,?,?)`, i+1, e.owner.id, strings.Repeat("a", 32), e.ws, strings.Repeat("c", 32))
	}
	now := time.Now()
	if err := e.svc.SweepExpired(t.Context(), now); err == nil {
		t.Fatal("stale identity accepted")
	}
	var n int
	if err := e.db.QueryRow("SELECT count(*) FROM cli_expiry WHERE retry_at=?", now.Add(time.Hour).UnixMilli()).Scan(&n); err != nil || n != 32 {
		t.Fatalf("expected 32 jobs waiting for retry, got %d %v", n, err)
	}
	e.expiryCount(33)
}

func TestExpiryKeepsAnOwedStopUntilConfirmed(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	for _, kind := range []string{"done", "revoked", "stopped"} {
		e.owedRow(e.owner.id, n, kind, kind)
	}
	for _, kind := range []string{"done", "revoked"} {
		var id int64
		if err := e.db.QueryRow("SELECT conversation_id FROM node_turns WHERE execution=?", kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.expireConversation(id)
	}
	check := func(want string) {
		t.Helper()
		var got string
		if err := e.db.QueryRow("SELECT group_concat(execution,',' ORDER BY execution) FROM node_turns").Scan(&got); err != nil || got != want {
			t.Fatalf("want %q got %q %v", want, got, err)
		}
	}
	check("revoked,stopped")
	e.svc.reapStops(t.Context())
	check("stopped")
}

func TestExpiryDoesNotObstructDeletingAWorkspaceWithAPendingClaim(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	if err := e.db.QueryRow("INSERT INTO workspaces(name) VALUES ('Other') RETURNING id").Scan(&e.ws); err != nil {
		t.Fatal(err)
	}
	id := e.conversation(e.owner)
	a := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if err := e.svc.useSession(t.Context(), id, a.pin(), expiryUUID); err != nil {
		t.Fatal(err)
	}
	e.expirySQL("INSERT INTO cli_copy_keys(conversation_id) VALUES(?)", id)
	e.expirySQL("INSERT INTO cli_file_copies(conversation_id,space_id,generation,folder,base_commit) VALUES(?,1,1,'test','')", id)
	e.expirySQL("UPDATE conversations SET trashed_at=1,purge_retry_at=2 WHERE id=?", id)
	e.expirySQL("DELETE FROM workspaces WHERE id=?", e.ws)
	e.expiryCount(0)
}

func TestExpiryRechecksTheGrantAndMembershipRightBeforeSending(t *testing.T) {
	for name, revoke := range map[string]func(e *turnEnv, node int64){
		"grant": func(e *turnEnv, node int64) { e.expirySQL("DELETE FROM node_workspaces WHERE node_id=?", node) },
		"membership": func(e *turnEnv, _ int64) {
			e.expirySQL("DELETE FROM memberships WHERE workspace_id=? AND user_id=?", e.ws, e.owner.id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			n := e.realNode(e.owner.id, clitest.Scenario{})
			e.accountOnNode(n, "claude", cliworker.Claude, 1)
			id := e.conversation(e.owner)
			files := clifiles.New(clifiles.Options{DB: e.db, Spaces: access.New(e.db, nil), Knowledge: knowledge.New(t.TempDir(), knowledge.Options{}), Conversations: notShared{}, Nodes: e.svc.NodeFiles(), Policy: agentpolicy.New(e.db), Account: e.svc.Account})
			t.Cleanup(files.Close)
			ctx := t.Context()
			if !files.Prepare(ctx, clifiles.Turn{Conversation: id, User: e.owner.id, Workspace: e.ws, Node: n.id}).Available {
				t.Fatal("no managed copy")
			}
			dir := n.filesDir(t, id)
			if err := os.WriteFile(filepath.Join(dir, "test.md"), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			e.expireConversation(id)
			e.link().resolve = func() { revoke(e, n.id) }
			if err := e.svc.SweepExpired(ctx, time.Now()); err == nil {
				t.Fatal("revoked placement accepted")
			}
			if got := n.count("POST", fmt.Sprintf("/files/%d/%d/expire", n.user, id)); got != 0 {
				t.Fatalf("expiry reached the node after revocation: %d", got)
			}
			assertExpired(t, filepath.Join(dir, "test.md"), false)
		})
	}
}
