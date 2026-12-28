package clifiles_test

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/conversations"
)

func (w *world) refuseAFile(path string) {
	w.t.Helper()
	w.put(w.alice, w.team, "a.md", "a")
	w.prepare()
	w.fw.edit(w.conv, path, "drawn")
	if err := w.svc.Release(bg, w.conv, true); err != nil {
		w.t.Fatal(err)
	}
}

func TestAPurgedAccountsRefusedFileIsNotToldInAnotherPersonsNewConversation(t *testing.T) {
	w := newWorld(t, nil)
	w.refuseAFile("private-plan.svg")
	if n, err := conversations.DeleteOwned(bg, w.db, w.alice); err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	next := w.conversation(w.bob)
	p := w.svc.Prepare(bg, clifiles.Turn{Conversation: next, User: w.bob, Workspace: w.ws, Agent: "claude"})
	if len(p.Summary.Changes) != 0 {
		t.Fatalf("another person is told of %+v", p.Summary.Changes)
	}
	if next == w.conv {
		t.Fatal("the new conversation has the deleted one's id")
	}
}

func (w *world) wantRemembered(conversation int64, want bool) {
	w.t.Helper()
	untold, given, locked := w.svc.RememberedForTest(conversation)
	if untold != want || given != want || locked != want {
		w.t.Fatalf("conversation %d: untold %v, given %v, locked %v, want %v", conversation, untold, given, locked, want)
	}
}

func TestAPassForgetsDeletedConversationsAndKeepsTheOthers(t *testing.T) {
	for name, remove := range map[string]func(w *world){
		"the conversation is deleted": func(w *world) { w.exec(`DELETE FROM conversations WHERE id = ?`, w.conv) },
		"its owner's account is purged": func(w *world) {
			if n, err := conversations.DeleteOwned(bg, w.db, w.alice); err != nil || n != 1 {
				w.t.Fatalf("deleted %d, %v", n, err)
			}
		},
		"its workspace is purged": func(w *world) { w.exec(`DELETE FROM workspaces WHERE id = ?`, w.ws) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, nil)
			deleted := w.conv
			w.svc.RememberForTest(deleted)
			live := w.conversationElsewhere()
			w.svc.RememberForTest(live)
			remove(w)
			if err := w.svc.ForgetDeleted(bg, w.now); err != nil {
				t.Fatal(err)
			}
			w.wantRemembered(deleted, false)
			w.wantRemembered(live, true)
		})
	}
}

func (w *world) conversationElsewhere() int64 {
	w.t.Helper()
	other := w.insert(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, other, w.bob)
	agentIDs++
	return w.insert(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES ((SELECT id FROM next_conversation), ?, ?, ?) RETURNING id`, other, w.bob, agentIDs)
}

func TestAPassForgetsMoreThanOneBatch(t *testing.T) {
	w := newWorld(t, nil)
	w.svc.RememberForTest(w.conv)
	last := w.conv + 2*clifiles.ForgetBatchForTest + 1
	for id := w.conv + 1; id <= last; id++ {
		w.svc.RememberForTest(id)
	}
	if err := w.svc.ForgetDeleted(bg, w.now); err != nil {
		t.Fatal(err)
	}
	for id := w.conv + 1; id <= last; id++ {
		w.wantRemembered(id, false)
	}
	w.wantRemembered(w.conv, true)
}

func TestAPassThatCannotAskTheDatabaseForgetsNothing(t *testing.T) {
	w := newWorld(t, nil)
	w.svc.RememberForTest(w.conv)
	w.exec(`DELETE FROM conversations WHERE id = ?`, w.conv)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := w.svc.ForgetDeleted(ctx, w.now); err == nil {
		t.Fatal("the pass hid its failure")
	}
	w.wantRemembered(w.conv, true)
}
