package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

func trashPath(ws, id int64) string { return path(ws, fmt.Sprintf("/%d", id)) }

func TestTrashIsOwnerOnlyAndRestoreKeepsArchive(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "member@example.com")
	conv := owner.create(ws, map[string]any{"title": privateTitle})
	one := trashPath(ws, conv.ID)
	body := map[string]any{}
	stale, err := e.svc.reach(t.Context(), ws, owner.id, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	admin.expect(404, "POST", one+"/trash", body)
	owner.expect(200, "PATCH", one, map[string]any{"archived": true})
	owner.expect(204, "POST", one+"/trash", body)
	admin.expect(404, "POST", one+"/restore", body)
	for _, suffix := range []string{"", "/events", "/messages", "/members", "/entries", "/model", "/cli-permissions"} {
		owner.expect(404, "GET", one+suffix, nil)
	}
	for _, suffix := range []string{"/messages", "/continue", "/notes", "/trash"} {
		owner.expect(404, "POST", one+suffix, body)
	}
	owner.expect(404, "PATCH", one, map[string]any{"archived": false})
	owner.expect(404, "PUT", one+fmt.Sprintf("/members/%d", admin.id), map[string]any{"role": "viewer"})
	if _, err := e.svc.share(t.Context(), stale, owner.id, admin.id, RoleViewer, false); !errors.Is(err, errNotFound) {
		t.Fatalf("stale share: %v", err)
	}
	if len(listOf(t, owner, ws, "?archived=true")) != 0 {
		t.Fatal("listed in archive")
	}
	if list, err := e.svc.ExportList(t.Context(), ws, owner.id); err != nil || len(list) != 0 || e.svc.ExportCheck(t.Context(), owner.id, stale) == nil {
		t.Fatal("exported trash", err)
	}
	if ok, err := Owns(t.Context(), e.db, ws, owner.id, conv.ID); ok || err != nil {
		t.Fatal("linked trash", err)
	}
	if found, err := OwnedBy(t.Context(), e.db, owner.id); err != nil || len(found) != 1 || found[0].AgentID != stale.agentID {
		t.Fatal("account deletion lost the conversation", err)
	}
	if got := admin.expect(200, "GET", path(ws, "/trash"), nil).Body.String(); strings.Contains(got, privateTitle) {
		t.Fatal("admin saw title")
	}
	rec := owner.expect(200, "GET", path(ws, "/trash"), nil)
	list := decode[TrashList](t, rec).Conversations
	if len(list) != 1 || list[0].Title != privateTitle || list[0].ID != conv.ID || strings.Contains(rec.Body.String(), "agent_id") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("trash list %s", rec.Body)
	}
	at, err := time.Parse(time.RFC3339Nano, list[0].TrashedAt)
	if err != nil || list[0].RestoreBefore != at.Add(30*24*time.Hour).Format(time.RFC3339Nano) {
		t.Fatal(list, err)
	}
	e.svc.agent = nil
	owner.expect(204, "POST", one+"/restore", body)
	owner.expect(404, "POST", one+"/restore", body)
	if restored := decode[Conversation](t, owner.expect(200, "GET", one, nil)); restored.ArchivedAt == nil || restored.Title != conv.Title || restored.agentIDForTest(t, e) != stale.agentID {
		t.Fatal(restored)
	}
	if len(e.rt.inputs[stale.agentID]) != 0 || len(members(t, owner, ws, conv.ID)) != 0 {
		t.Fatal("restore submitted or shared")
	}
}

func TestTrashRefusesBusyWaitingUnknownAndShared(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	conv := owner.create(ws, nil)
	agent := conv.agentIDForTest(t, e)
	one := trashPath(ws, conv.ID)
	trash := func(status int) {
		owner.expect(status, "POST", one+"/trash", map[string]any{})
		owner.expect(200, "GET", one, nil)
	}
	e.rt.busy = map[int64]bool{agent: true}
	trash(409)
	e.rt.busy[agent] = false
	e.rt.busyErr = errors.New("private runtime output")
	trash(503)
	e.rt.busyErr = nil
	e.svc.SetCLIQuestions(&fakeQuestions{user: owner.id, conv: conv.ID})
	trash(409)
	e.svc.SetCLIQuestions(nil)
	e.shareWith(owner, ws, conv.ID, other)
	trash(409)
	other.expect(403, "POST", one+"/trash", map[string]any{})
	other.expect(204, "DELETE", one+fmt.Sprintf("/members/%d", other.id), map[string]any{})
	e.svc.agent = nil
	trash(503)
}

func TestTrashRechecksAtWrite(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		status    int
	}{
		{"disabled", `UPDATE users SET disabled_at='now' WHERE id=?1`, 404},
		{"removed", `DELETE FROM memberships WHERE user_id=?1`, 404},
		{"share", `INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?2,?3,'viewer',?1)`, 409},
		{"turn", `INSERT INTO continue_attempts(id,conversation_id,after_entry,expect_revision,provider,model_id,admit_by,created_at) VALUES (lower(hex(randomblob(16))),?2,1,1,'a','b',1,1)`, 409},
		{"replaced", `DROP TRIGGER conversations_keep_purged_id; DELETE FROM conversations WHERE id=?2; INSERT INTO conversations (id, workspace_id,owner_id,agent_id) VALUES (?2,?4,?1,888)`, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, false)
			admin, ws := e.setup()
			owner := e.invite(admin, ws, "member@example.com")
			c := owner.create(ws, nil)
			e.rt.busyHook = func() {
				if _, err := e.db.Exec(tc.sql, owner.id, c.ID, admin.id, ws); err != nil {
					t.Fatal(err)
				}
			}
			owner.expect(tc.status, "POST", trashPath(ws, c.ID)+"/trash", map[string]any{})
			if e.count("SELECT count(*) FROM conversations WHERE trashed_at IS NOT NULL") != 0 {
				t.Fatal("stale delete")
			}
		})
	}
}

func TestTrashInterruptsOwnerBeforeNextEvent(t *testing.T) {
	e, srv, owner, ws, c := newStreamEnv(t)
	e.svc.heartbeat = time.Hour
	s := owner.openEvents(srv, ws, c.ID)
	watch := e.rt.watch(t, 0)
	owner.expect(204, "POST", trashPath(ws, c.ID)+"/trash", map[string]any{})
	watch.offer(t, `{"type":"value","value":{"text":"private"}}`)
	s.expectEnd(interruptedLine)
}

func TestTrashStopsToolsAndScheduledRetries(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	st := Start{Workspace: ws, User: owner.id, Title: "Daily", Prompt: "do work", Origin: Origin{Kind: "routine", Key: "routine-run:42", RoutineID: 17}}
	started, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	c := started.Conversation
	owner.expect(204, "POST", trashPath(ws, c.ID)+"/trash", map[string]any{})
	if _, err := PrincipalOf(t.Context(), e.db, c.ID); !errors.Is(err, ErrInactive) {
		t.Fatal(err)
	}
	if _, err := e.svc.Start(t.Context(), st); !errors.Is(err, errNotFound) {
		t.Fatal("retried scheduled turn", err)
	}
	if rows, err := e.svc.Recent(t.Context(), ws, owner.id, 100); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

type trashRuntime struct {
	*fakeRuntime
	retired, purged []int64
	fail            error
	during          func()
}

func (rt *trashRuntime) Conversations(context.Context) ([]agentrt.ConversationInfo, error) {
	return nil, nil
}

func (rt *trashRuntime) RetireConversation(_ context.Context, id int64) error {
	rt.retired = append(rt.retired, id)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for key, conversation := range rt.keyed {
		if conversation == id {
			delete(rt.keyed, key)
		}
	}
	return nil
}

func (rt *trashRuntime) PurgeConversation(_ context.Context, id int64) error {
	rt.purged = append(rt.purged, id)
	if rt.during != nil {
		rt.during()
	}
	return rt.fail
}

func TestTrashExpiryClaimRetryAndIdentity(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	keep := owner.create(ws, nil)
	c := owner.create(ws, nil)
	id := c.agentIDForTest(t, e)
	one := trashPath(ws, c.ID)
	rt := &trashRuntime{fakeRuntime: e.rt, fail: errors.New("private transcript")}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	owner.expect(204, "POST", one+"/trash", map[string]any{})
	at := time.UnixMilli(int64(e.count("SELECT trashed_at FROM conversations WHERE id=?", c.ID)))
	expires := at.Add(trashWindow)
	if err := e.svc.sweepTrash(t.Context(), expires.Add(-time.Millisecond)); err != nil || len(rt.retired) != 0 {
		t.Fatal("early purge", err)
	}
	rt.during = func() {
		owner.expect(404, "POST", one+"/restore", map[string]any{})
		if err := e.svc.sweepTrash(t.Context(), expires); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.svc.sweepTrash(t.Context(), expires); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("failure not sanitized", err)
	}
	rt.during = nil
	if err := e.svc.sweepTrash(t.Context(), expires.Add(time.Minute)); err != nil || len(rt.purged) != 1 {
		t.Fatal("immediate retry", err)
	}
	if e.count("SELECT count(*) FROM conversations WHERE purge_retry_at IS NOT NULL") != 1 {
		t.Fatal("claim lost")
	}
	rt.fail = &agentrt.StatusError{Code: http.StatusNotFound}
	for range 2 {
		if err := e.svc.sweepTrash(t.Context(), expires.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(rt.retired, []int64{id, id}) || !slices.Equal(rt.purged, rt.retired) {
		t.Fatalf("retired %v purged %v", rt.retired, rt.purged)
	}
	if e.count("SELECT count(*) FROM conversations") != 1 {
		t.Fatal("purge did not remove just one conversation")
	}
	owner.expect(200, "GET", trashPath(ws, keep.ID), nil)
	if _, err := e.db.Exec("INSERT INTO conversations (workspace_id,owner_id,agent_id) VALUES (?,?,?)", ws, owner.id, 777); err == nil {
		t.Fatal("implicit insert reused a retired id")
	}
	if next := owner.create(ws, nil); next.ID <= c.ID {
		t.Fatal("old link or draft would address new conversation")
	}
}

func TestTrashRestoreWinsAndAccountDeletionTakesPrecedence(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	rt := &trashRuntime{fakeRuntime: e.rt}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	one := trashPath(ws, owner.create(ws, nil).ID)
	owner.expect(204, "POST", one+"/trash", map[string]any{})
	owner.expect(204, "POST", one+"/restore", map[string]any{})
	if err := e.svc.sweepTrash(t.Context(), time.Now().Add(31*24*time.Hour)); err != nil || len(rt.purged) > 0 {
		t.Fatal("purged restored", err)
	}
	owner.expect(204, "POST", one+"/trash", map[string]any{})
	if _, err := e.db.Exec(`UPDATE conversations SET trashed_at=round(unixepoch('subsec')*1000)-?`, trashWindow.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	owner.expect(404, "POST", one+"/restore", map[string]any{})
	if len(decode[TrashList](t, owner.expect(200, "GET", path(ws, "/trash"), nil)).Conversations) != 0 {
		t.Fatal("listed expired trash")
	}
	if _, err := e.db.Exec(`INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES (?,'now','later')`, owner.id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.sweepTrash(t.Context(), time.Now()); err != nil || len(rt.purged) > 0 {
		t.Fatal("raced account purge", err)
	}
}

func TestTrashCannotOvertakeTurnAdmission(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	one := trashPath(ws, c.ID)
	started, finish := make(chan struct{}), make(chan struct{})
	e.rt.onSubmit = func() { close(started); <-finish }
	result := make(chan int, 1)
	sending := *owner
	go func() { result <- sending.do("POST", one+"/messages", map[string]any{"content": "hi"}).Code }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(finish)
		t.Fatal("send did not reach the runtime")
	}
	e.admitsBriefly()
	rec := owner.do("POST", one+"/trash", map[string]any{})
	close(finish)
	<-result
	if rec.Code != 409 || e.rt.busyCalls.Load() != 0 {
		t.Fatalf("trash overtook admission: %d", rec.Code)
	}
	owner.expect(200, "GET", one, nil)
}

func TestTrashRestoreRefusesAnOwnerWhoLostAccess(t *testing.T) {
	for _, change := range []string{disableOwnerSQL, `DELETE FROM memberships WHERE user_id=?`} {
		e := newEnv(t, false)
		admin, ws := e.setup()
		owner := e.invite(admin, ws, "owner2@example.com")
		one := trashPath(ws, owner.create(ws, nil).ID)
		owner.expect(204, "POST", one+"/trash", map[string]any{})
		if _, err := e.db.Exec(change, owner.id); err != nil {
			t.Fatal(err)
		}
		if got := owner.do("POST", one+"/restore", map[string]any{}); got.Code < 400 || got.Code >= 500 {
			t.Fatalf("restore returned %d", got.Code)
		}
		if e.count("SELECT count(*) FROM conversations WHERE trashed_at IS NOT NULL") != 1 {
			t.Fatal("restored after losing access")
		}
	}
}

func TestTrashCleanupIsBoundedAndContinuesAfterRestart(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	for i := 1; i <= 33; i++ {
		if _, err := e.db.Exec("INSERT INTO conversations(workspace_id,owner_id,agent_id,trashed_at) VALUES(?,?,?,1)", ws, owner.id, i); err != nil {
			t.Fatal(err)
		}
	}
	rt := &trashRuntime{fakeRuntime: e.rt}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	if err := e.svc.sweepTrash(t.Context(), time.Now()); err != nil || len(rt.purged) != 32 {
		t.Fatalf("pass purged %d: %v", len(rt.purged), err)
	}
	restarted := New(e.db, e.svc.agent)
	closeWithTest(t, restarted)
	restarted.StartTrashCleanup()
	waitFor(t, "the next startup to finish cleanup", func() bool { return e.count("SELECT count(*) FROM conversations") == 0 })
}

func TestTrashPausesUntilEnabledAndBackInWorkspace(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "absent@example.com")
	rt := &trashRuntime{fakeRuntime: e.rt}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, enableFirst := range []bool{true, false} {
		c := owner.create(ws, nil)
		one := trashPath(ws, c.ID)
		owner.expect(204, "POST", one+"/trash", map[string]any{})
		run("UPDATE conversations SET trashed_at = trashed_at - ? WHERE id = ?", 29*24*time.Hour.Milliseconds(), c.ID)
		run(disableOwnerSQL, owner.id)
		run("UPDATE conversations SET trash_paused_at = trash_paused_at - ?, trashed_at = trashed_at - ? WHERE id = ?", trashWindow.Milliseconds(), trashWindow.Milliseconds(), c.ID)
		run("DELETE FROM memberships WHERE user_id=?", owner.id)
		enable := func() { run("UPDATE users SET disabled_at=NULL WHERE id=?", owner.id) }
		rejoin := func() { run("INSERT INTO memberships (workspace_id,user_id,role) VALUES (?,?,'member')", ws, owner.id) }
		if enableFirst {
			enable()
		} else {
			rejoin()
		}
		if err := e.svc.sweepTrash(t.Context(), time.Now()); err != nil || len(rt.purged) > 0 {
			t.Fatal("purged during absence", err)
		}
		if enableFirst {
			rejoin()
		} else {
			enable()
		}
		if err := e.svc.sweepTrash(t.Context(), time.Now()); err != nil || len(rt.purged) > 0 {
			t.Fatal("lost recovery time", err)
		}
		if e.count("SELECT trash_paused_ms FROM conversations WHERE id=?", c.ID) < int(trashWindow.Milliseconds()) {
			t.Fatal("pause did not cover absence")
		}
		if e.count("SELECT count(*) FROM conversations c WHERE c.id=?4 AND "+recoverable, owner.id, ws, trashWindow.Milliseconds(), c.ID) != 1 {
			t.Fatal("restore unavailable after rejoining")
		}
	}
}

func TestAChatWhoseRoutineRunIsOpenOrWaitsStaysOutOfTheTrash(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO routines (id,workspace_id,owner_id,title,prompt,calendar,notify,created_at,updated_at) VALUES (17,?,?,'r','p','{}','agent','now','now')`, ws, owner.id)
	started, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Title: "Daily", Prompt: "do work", Origin: Origin{Kind: "routine", Key: "routine-run:42", RoutineID: 17}})
	if err != nil {
		t.Fatal(err)
	}
	one := trashPath(ws, started.Conversation.ID)
	exec(`INSERT INTO routine_runs (id,routine_id,occurrence,state,conversation_id,started_at,wait_reason) VALUES (42,17,'o','running',?,'now','approval')`, started.Conversation.ID)
	owner.expect(409, "POST", one+"/trash", map[string]any{})
	owner.expect(200, "GET", one, nil)
	exec(`UPDATE routine_runs SET state='done', wait_reason='' WHERE id=42`)
	owner.expect(204, "POST", one+"/trash", map[string]any{})
}
