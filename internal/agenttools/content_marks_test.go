package agenttools

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
)

func TestSearchLeavesOutMailChatsAndMarksForOwnerOnlyHits(t *testing.T) {
	w := newWorld(t)
	_, mail := w.accounts()
	src := &fakeTranscripts{text: map[int64]string{}}
	w.tools.SetConversations(conversations.New(w.db, nil))
	w.tools.o.Search.SetConversations(src)
	private := w.conversation(w.one, w.alice)
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, mail)] = "zanzibar tickets\n"
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, private)] = "nothing\n"
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, w.aliceConv)] = "nothing\n"
	w.ok(mail, "read_mail", accountCalls["read_mail"])
	w.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, private)

	find := func(query string) map[string]any {
		return w.ok(w.aliceConv, "search_conversations", map[string]any{"query": query})
	}
	if out := find("zanzibar"); len(hits(out, "conversation_id")) != 0 || out["notice"] != nil || w.isOwnerOnly(w.aliceConv) {
		t.Fatalf("a mail chat was found or marked the caller: %v", out)
	}
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, private)] = "zanzibar figures\n"
	w.exec(`UPDATE conversations SET updated_at = '2030-01-01T00:00:00.000Z' WHERE id = ?`, private)
	out := find("zanzibar")
	if got := hits(out, "conversation_id"); len(got) != 1 || got[0] != fmt.Sprint(private) {
		t.Fatalf("found %v, want only the owner-only chat %d", got, private)
	}
	if out["notice"] == nil || !w.isOwnerOnly(w.aliceConv) || w.accountContent(w.aliceConv) {
		t.Fatalf("%v; owner-only %v, account %v", out, w.isOwnerOnly(w.aliceConv), w.accountContent(w.aliceConv))
	}
}

func TestAChildAMailChatWritesToCanWriteNoDocument(t *testing.T) {
	w := newWorld(t)
	token := w.childToken()
	job := w.insert(`SELECT id FROM conversation_children`)
	doc := func(name string) map[string]any {
		return map[string]any{"space_id": w.shared, "path": "Drafts/" + name, "content": accountText}
	}
	if code, out := w.callWith(token, "write_doc", doc("before.md")); code != http.StatusOK {
		t.Fatalf("before = %d %v", code, out)
	}
	w.exec(`UPDATE conversations SET account_tools = 'on' WHERE id = ?`, w.aliceConv)
	w.tools.o.Accounts = &accountProbe{}
	w.ok(w.aliceConv, "read_mail", accountCalls["read_mail"])
	p := conversations.Principal{Conversation: w.aliceConv, Workspace: w.one, User: w.alice, AgentConversation: w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, w.aliceConv)}
	if err := w.tools.conversations.Load().ActOnChild(t.Context(), p, 123, "rename", conversations.ChildAction{ID: job, Round: 1, Text: accountText}); err != nil {
		t.Fatal(err)
	}
	if code, out := w.callWith(token, "write_doc", doc("after.md")); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("after the parent wrote to it = %d %v", code, out)
	}
}

func TestAChildsMailTextIsWithheldFromAParentWithoutItsMark(t *testing.T) {
	const secret = "the mail said zanzibar"
	w := newWorld(t)
	w.childToken()
	job := w.insert(`SELECT id FROM conversation_children`)
	child := w.insert(`SELECT id FROM conversations WHERE origin = 'child:' || ?`, job)
	w.exec(`UPDATE conversation_children SET state = 'done', reply = ? WHERE id = ?`, secret, job)
	w.exec(`UPDATE conversations SET owner_only_content = 1, account_content = 1 WHERE id = ?`, child)
	for name, args := range map[string]map[string]any{
		"read_child_conversation": {"id": job},
		"wait_conversations":      {"ids": []int64{job}},
	} {
		out := fmt.Sprint(w.ok(w.aliceConv, name, args))
		if strings.Contains(out, "zanzibar") || !strings.Contains(out, "state:withheld") || w.accountContent(w.aliceConv) || w.isOwnerOnly(w.aliceConv) {
			t.Fatalf("%s = %s", name, out)
		}
	}
}
