//go:build unix

package cliaccounts

import (
	"context"
	"slices"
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

type workerWithTurns struct {
	Worker
	known []cliworker.KnownTurn
	err   error
}

func (c workerWithTurns) KnownTurns(context.Context) ([]cliworker.KnownTurn, error) {
	return c.known, c.err
}

func TestThePersonsRunningChatsComeFromTheWorkerAfterARestart(t *testing.T) {
	e := newTurnEnv(t)
	mine := e.owner.id
	e.svc.worker = accountWorker{s: e.svc, w: workerWithTurns{known: []cliworker.KnownTurn{
		{ID: "a", User: mine, Conversation: 11}, {ID: "b", User: mine, Conversation: 12, Over: true}, {ID: "c", User: mine + 1, Conversation: 13}, {ID: "d", User: mine},
	}}}
	if got, err := e.svc.RunningChats(t.Context(), mine); err != nil || !slices.Equal(got, []int64{11}) {
		t.Fatalf("got %v, %v", got, err)
	}
	e.svc.worker = accountWorker{s: e.svc, w: workerWithTurns{err: cliworker.ErrUnreachable}}
	if _, err := e.svc.RunningChats(t.Context(), mine); err == nil {
		t.Fatal("a worker that is away said that nothing runs")
	}
}
