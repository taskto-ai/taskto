package nodes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestACancelAfterTheGuardPassedIsRefusedAndTheMessageStillRunsOnce(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 0)
	var canceled int
	w.sender.afterGuard = func() {
		rec := w.request("DELETE", fmt.Sprintf("/api/me/nodes/%d/waits/1", w.node.NodeID), "", 1, "192.0.2.1:1")
		canceled = rec.Code
	}
	w.connect(w.node.Credential, 1, w.node.NodeID)
	w.run()
	if canceled != http.StatusNotFound {
		t.Fatalf("a cancel after dispatch was reserved answered %d", canceled)
	}
	if w.sender.times("node-wait:1") != 1 {
		t.Fatalf("sent %v", w.sender.sent)
	}
	if state, _, content := w.state(1); state != "sent" || content != "" {
		t.Fatalf("the wait is %q holding %q", state, content)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action='node_wait_canceled'`); n != 0 {
		t.Fatalf("a refused cancel recorded %d events", n)
	}
}

func TestAWakeNeverDispatchesToAnotherComputerOrAHostedProvider(t *testing.T) {
	for name, target := range map[string]WakeTarget{
		"a hosted provider":     {Provider: "anthropic"},
		"another CLI":           {Provider: "cli-codex"},
		"another account of it": {Provider: "cli-claude", Account: "claude-2.1"},
		"an account of another": {Provider: "cli-codex", Account: "codex.2"},
		"an older generation":   {Provider: "cli-claude", Account: "claude.9"},
		"a bare handle":         {Provider: "cli-claude", Account: "claude"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWaitWorld(t)
			w.mustWait(2, 0)
			chosen := target
			w.sender.target = &chosen
			w.connect(w.node.Credential, 1, w.node.NodeID)
			w.run()
			if w.sender.delivered() != 0 {
				t.Fatalf("a wake sent %v to %+v", w.sender.sent, target)
			}
			if state, reason, content := w.state(1); state != "refused" || reason != reasonPlacement || content != "" {
				t.Fatalf("the wait is %q %q holding %q", state, reason, content)
			}
		})
	}
	w := newWaitWorld(t)
	w.mustWait(2, 0)
	same := WakeTarget{Provider: "cli-claude", Account: "claude.1"}
	w.sender.target = &same
	w.connect(w.node.Credential, 1, w.node.NodeID)
	w.run()
	if w.sender.delivered() != 1 {
		t.Fatal("the account the message was placed on was refused")
	}
}

func TestLeavingOneWorkspaceKeepsTheExpiryOfWaitsInAnother(t *testing.T) {
	w := newWaitWorld(t)
	mustExec(t, w.s.db, `INSERT INTO conversations(id, workspace_id, owner_id, agent_id, title) VALUES (2, 3, 1, 101, 'other')`)
	now := w.s.now().UnixMilli()
	for _, row := range []struct {
		conversation, workspace, entry int64
		hours                          int
	}{{1, 1, 2, 1}, {2, 3, 2, 2}} {
		mustExec(t, w.s.db, `INSERT INTO node_waits(user_id,node_id,workspace_id,conversation_id,account_id,generation,entry,content,created_at,expires_at) VALUES(1,?,?,?,1,0,?,'hello',?,?)`,
			w.node.NodeID, row.workspace, row.conversation, row.entry, now, now+int64(row.hours)*int64(time.Hour/time.Millisecond))
		if err := w.s.write(context.Background(), func(tx *sql.Tx) error {
			return w.s.armWaitExpiry(context.Background(), tx, 1, row.workspace)
		}); err != nil {
			t.Fatal(err)
		}
	}
	if n := w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=?`, string(KindWaitExpire)); n != 2 {
		t.Fatalf("%d expiry jobs for two workspaces", n)
	}
	mustExec(t, w.s.db, `DELETE FROM memberships WHERE workspace_id=1 AND user_id=1`)
	if state, reason, content := w.state(1); state != "canceled" || reason != "left" || content != "" {
		t.Fatalf("a wait of the workspace left is %q %q holding %q", state, reason, content)
	}
	w.advance(3 * time.Hour)
	w.run()
	if state, _, content := w.state(2); state != "expired" || content != "" {
		t.Fatalf("the wait of the workspace kept is %q holding %q", state, content)
	}
}

func TestRemovingAComputerEndsItsWaitsAndFreesTheirSlots(t *testing.T) {
	w := newWaitWorld(t)
	w.mustWait(2, 0)
	w.mustWait(3, 0)
	if err := w.s.Revoke(context.Background(), 1, w.node.NodeID); err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 2; id++ {
		if state, reason, content := w.state(id); state != "canceled" || reason != "removed" || content != "" {
			t.Fatalf("wait %d is %q %q holding %q", id, state, reason, content)
		}
	}
	if n := w.count(`SELECT count(*) FROM node_waits WHERE state IN ('open','sending')`); n != 0 {
		t.Fatalf("%d waits stay open", n)
	}
}

func TestAWaitNeedsAMessageThatReallyFailedForAnOfflineComputer(t *testing.T) {
	w := newWaitWorld(t)
	w.sender.offline = ErrWaitInvalid
	if r := w.wait(1, w.node.NodeID, 2, 0); r.code != 400 {
		t.Fatalf("an entry that is no offline failure: %d %s", r.code, r.body)
	}
	w.sender.offline = ErrWaitNotFound
	if r := w.wait(1, w.node.NodeID, 2, 0); r.code != 404 {
		t.Fatalf("an entry of another conversation: %d %s", r.code, r.body)
	}
	w.sender.offline = errors.New("the transcript is unreadable")
	if r := w.wait(1, w.node.NodeID, 2, 0); r.code == 201 {
		t.Fatalf("a wait was made without reading the message: %d", r.code)
	}
	w.sender.offline = nil
	other := "something the person never sent"
	w.sender.message = &other
	if r := w.wait(1, w.node.NodeID, 2, 0); r.code != 400 || !strings.Contains(r.body, "bad_request") && r.code != 400 {
		t.Fatalf("another text: %d %s", r.code, r.body)
	}
	if n := w.count(`SELECT count(*) FROM node_waits`); n != 0 {
		t.Fatalf("%d waits were made from refused requests", n)
	}
	w.sender.message = nil
	if r := w.wait(1, w.node.NodeID, 2, 0); r.code != 201 {
		t.Fatalf("the message that failed: %d %s", r.code, r.body)
	}
}

func TestAGraceThatWouldOverflowWhenConvertedIsNotBelieved(t *testing.T) {
	for _, seconds := range []int64{18446744134, 1 << 62, -1} {
		w := newWaitWorld(t)
		w.upHealthy(1, w.node.NodeID, w.node.Credential, graceHealthy(int(seconds)))
		eventually(t, "the grace to be read", func() bool { return w.s.Grace(context.Background(), w.node.NodeID) == DefaultTunnelGrace })
		if n := w.count(`SELECT count(*) FROM nodes WHERE id=? AND grace_seconds IS NOT NULL`, w.node.NodeID); n != 0 {
			t.Fatalf("%d seconds were stored", seconds)
		}
	}
}
