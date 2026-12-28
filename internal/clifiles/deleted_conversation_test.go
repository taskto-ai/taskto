package clifiles_test

import (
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

func TestReleasingADeletedConversationForgetsWhatIsKeptInMemoryForIt(t *testing.T) {
	w := newWorld(t, nil)
	w.refuseAFile("drawing.svg")
	if !w.svc.RemembersForTest(w.conv) {
		t.Fatal("nothing was kept for the conversation")
	}
	w.exec(`DELETE FROM conversations WHERE id = ?`, w.conv)
	w.svc.ReleaseAsync(w.conv)
	w.svc.Close()
	if w.svc.RemembersForTest(w.conv) {
		t.Fatal("a deleted conversation is still in memory")
	}
}
