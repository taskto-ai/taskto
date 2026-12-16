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

func TestOwnerCanStopOneWaitingChildWithoutStoppingTheGroup(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	id, sibling := f.open("question"), f.open("other")
	f.tick()
	stop := f.endpoint("children/stop")
	body := ChildAction{ID: id, Round: 1}
	f.owner.expect(409, "POST", stop, body)
	f.finish(f.expect(id, "running"))
	f.exec("UPDATE conversation_children SET question=? WHERE id=?", `{"text":"Which?"}`, id)
	f.tick()
	other := f.invite(f.owner, f.p.Workspace, "other@example.com")
	other.expect(404, "POST", stop, body)
	f.owner.expect(409, "POST", stop, ChildAction{ID: id, Round: 2})
	f.owner.expect(204, "POST", stop, body)
	f.owner.expect(409, "POST", stop, body)
	f.tick()
	f.expect(id, "stopped")
	f.finish(f.expect(sibling, "running"))
	f.finish(f.p.AgentConversation)
	f.tick()
	for _, c := range f.family().Children {
		if !c.Joined || c.Question != nil || c.ID == sibling && c.State != "done" {
			t.Fatal(c)
		}
	}
}
