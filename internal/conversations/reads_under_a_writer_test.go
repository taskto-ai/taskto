package conversations

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db/dbtest"
)

func TestReadsOfChildConversationsDoNotWaitForAWriter(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	job := f.open("a")
	f.tick()
	agent := f.expect(job, "running")
	var child int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id = ?", agent).Scan(&child); err != nil {
		t.Fatal(err)
	}
	accounts := auth.New(f.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}})

	var writer *sql.Tx
	var err error
	dbtest.Apart(func() { writer, err = f.db.BeginTx(t.Context(), nil) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Rollback() })

	for name, read := range map[string]func(context.Context) error{
		"the children of a conversation": func(ctx context.Context) error {
			family, err := f.svc.Children(ctx, f.p, nil)
			if err == nil && len(family.Children) != 1 {
				t.Errorf("children = %v", family.Children)
			}
			return err
		},
		"the list of conversations": func(ctx context.Context) error {
			items := []ConversationListItem{
				{Conversation: Conversation{ID: f.p.Conversation, agentID: f.p.AgentConversation}},
				{Conversation: Conversation{ID: child, agentID: agent}},
			}
			err := f.svc.nestChildren(ctx, f.p.Workspace, f.p.User, items)
			if err == nil && items[1].ParentID != f.p.Conversation {
				t.Errorf("parent = %d", items[1].ParentID)
			}
			return err
		},
		"the scope of a child's tools": func(ctx context.Context) error {
			scope, err := f.svc.ChildScope(ctx, child)
			if err == nil && scope.ID != job {
				t.Errorf("scope = %+v", scope)
			}
			return err
		},
		"the model source of a new child": func(ctx context.Context) error {
			_, _, err := f.svc.childModelSource(ctx, f.p, f.request("b"), [32]byte{})
			return err
		},
		"an assistant's pending request": func(ctx context.Context) error {
			_, _, err := f.svc.pendingAssistant(ctx, auth.AssistantClient{Accounts: accounts, User: f.p.User}, 1)
			if errors.Is(err, auth.ErrTokenInvalid) {
				return nil
			}
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		if err := read(ctx); err != nil {
			t.Errorf("%s, while a writer holds the lock: %v", name, err)
		}
		cancel()
	}
}
