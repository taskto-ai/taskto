package toolapproval_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/toolapproval"
)

func TestWaitingListsOnlyTheOwnersLiveQuestionsOfOneConversation(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	other := w.conversationOf(1, s.user)
	stranger := w.person(1)
	asked := w.ask(s.call("write_doc", `{"title":"plan"}`))
	w.ask(toolapproval.Call{Workspace: 1, User: s.user, Conversation: other, Tool: "write_doc", Class: "write", Args: []byte(`{"title":"elsewhere"}`)})

	list, err := w.store.Waiting(context.Background(), s.user, s.conversation)
	if err != nil || len(list) != 1 || list[0].ID != asked.ID || list[0].Class != "write" || list[0].Tool != "write_doc" || !strings.Contains(list[0].Summary, "plan") {
		t.Fatalf("the owner's list = %+v, %v", list, err)
	}
	if got := list[0].ExpiresAt.Sub(list[0].AskedAt); got != toolapproval.Life {
		t.Fatalf("the question lives %v, want %v", got, toolapproval.Life)
	}
	if list, err := w.store.Waiting(context.Background(), stranger, s.conversation); err != nil || len(list) != 0 {
		t.Fatalf("a stranger's list = %+v, %v", list, err)
	}

	w.now = w.now.Add(toolapproval.Life + time.Second)
	if list, err := w.store.Waiting(context.Background(), s.user, s.conversation); err != nil || len(list) != 0 {
		t.Fatalf("an expired question is listed: %+v, %v", list, err)
	}
}

func TestReplyIsTheOwnersAndOnlyForAQuestionOfThisKind(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	stranger := w.person(1)
	q := w.ask(s.call("write_doc", `{"title":"plan"}`))
	ctx := context.Background()

	if err := w.store.Reply(ctx, stranger, s.conversation, q.ID, true); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("a stranger's reply = %v", err)
	}
	if err := w.store.Reply(ctx, s.user, s.conversation, "na_"+strings.Repeat("0", 32), true); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("a reply to another kind of id = %v", err)
	}
	if got := w.state(q.ID); got != "pending" {
		t.Fatalf("the row is %s after refused replies", got)
	}
	if err := w.store.Reply(ctx, s.user, s.conversation, q.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := w.store.Reply(ctx, s.user, s.conversation, q.ID, true); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("a second reply = %v", err)
	}
	if got := w.state(q.ID); got != "denied" {
		t.Fatalf("the row is %s, want denied", got)
	}
}
