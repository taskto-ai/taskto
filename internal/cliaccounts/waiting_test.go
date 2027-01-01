package cliaccounts

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/waiting"
)

func TestAnOfflineComputersChatIsUnreadAndItsServerQuestionStillListed(t *testing.T) {
	e := newTurnEnv(t)
	conv := e.conversation(e.owner)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.openNodeTurn(e.owner.id, e.ws, conv, n.id, e.accountOnNode(n, "claude", cliworker.Claude, 1), fmtID(conv, "first"))
	chats := conversations.New(e.db, nil)
	chats.SetCLIQuestions(e.svc)
	permissions := chats.WaitingSources(func(context.Context, int64) ([]int64, error) { return []int64{conv}, nil })[0]
	read := func() waiting.List {
		t.Helper()
		got, err := permissions.Read(t.Context(), e.ws, e.owner.id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("online: %+v", got)
	}
	n.outOfReach()
	if got := read(); len(got.Items) != 0 || len(got.Unread) != 1 || got.Unread[0].Computer != "Laptop" || *got.Unread[0].Target != waiting.Chat(conv) {
		t.Fatalf("offline: %+v", got)
	}
	until := time.Now().Add(time.Minute).Truncate(time.Millisecond)
	if _, err := e.db.Exec(`INSERT INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at)
		SELECT 'na_' || lower(hex(randomblob(16))), execution, user_id, conversation_id, 'write_doc', lower(hex(randomblob(32))), '', 'path: "x"', 'pending', ?, ?
		FROM node_turns WHERE conversation_id = ? AND ended_at IS NULL`, time.Now().UnixMilli(), until.UnixMilli(), conv); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got.Items) != 1 || got.Items[0].Until == nil || !got.Items[0].Until.Equal(until) || len(got.Unread) != 1 {
		t.Fatalf("offline with a question of the server's own: %+v", got)
	}
}
