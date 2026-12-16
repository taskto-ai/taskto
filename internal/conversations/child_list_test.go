package conversations

import "testing"

func TestDelegationListsOnlyPrivateLinks(t *testing.T) {
	f := newChildEnv(t)
	f.sharedSpace()
	f.delegate()
	id := f.open("nested")
	f.tick()
	agent := f.expect(id, "running")
	child := f.family().Children[0].Conversation
	f.finish(agent)
	f.exec("UPDATE conversation_children SET question=? WHERE id=?", `{"text":"Which?"}`, id)
	f.tick()
	items := itemsOf(t, f.owner, f.p.Workspace, "")
	if items[child].ParentID != f.p.Conversation || items[f.p.Conversation].PendingQuestions != 1 {
		t.Fatal(items)
	}
	f.exec("UPDATE conversations SET tools_held=1 WHERE id=?", child)
	items = itemsOf(t, f.owner, f.p.Workspace, "")
	if items[child].ParentID != 0 || items[f.p.Conversation].PendingQuestions != 0 {
		t.Fatal("child with tools held remained linked")
	}
	f.exec("UPDATE conversations SET tools_held=0 WHERE id=?", child)
	f.exec("DELETE FROM space_members WHERE space_id=?", f.space)
	items = itemsOf(t, f.owner, f.p.Workspace, "")
	if items[child].ParentID != 0 || items[f.p.Conversation].PendingQuestions != 0 {
		t.Fatal(items)
	}
}
