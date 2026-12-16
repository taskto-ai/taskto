package agenttools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

func TestChildScopeOnlyTouchesReservedDocuments(t *testing.T) {
	w := newWorld(t)
	svc := conversations.New(w.db, nil)
	w.tools.SetConversations(svc)
	if err := svc.EnableChildren(t.Context(), schedule.New(w.db, w.tools.o.Access, schedule.Options{}), w.tools.o.Access); err != nil {
		t.Fatal(err)
	}
	group := w.insert("INSERT INTO conversation_delegations(parent_id,submission) VALUES (?,123) RETURNING id", w.aliceConv)
	id := w.insert(`INSERT INTO conversation_children(parent_id,owner_id,workspace_id,parent_agent,request_key,fingerprint,space_id,generation,folder,target,title,prompt,provider,model,effort,state,delegation)
 SELECT c.id,c.owner_id,c.workspace_id,c.agent_id,'one',x'00',s.id,s.generation,'drafts','Drafts','Test','','script','script-1','','running',?
 FROM conversations c JOIN spaces s ON s.id=? WHERE c.id=? RETURNING id`, group, w.shared, w.aliceConv)
	conversation := w.insert(`INSERT INTO conversations(workspace_id,owner_id,agent_id,origin_kind,origin,origin_space_id) VALUES (?,?,90001,'child','child:'||?,?) RETURNING id`, w.one, w.alice, id, w.shared)
	token := "Bearer " + w.tools.ChildCapability(conversation, 90001, 1)
	doc := func(space int64, name string) map[string]any {
		return map[string]any{"space_id": space, "path": name, "content": "Draft"}
	}
	for _, a := range []map[string]any{doc(w.shared, "Drafts-other/a.md"), doc(w.shared, "Drafts/../a.md"), doc(w.alicePrivate, "Drafts/a.md")} {
		if code, _ := w.callWith(token, "write_doc", a); code != 404 {
			t.Fatal(a, code)
		}
	}
	for _, name := range []string{"answer_question", "open_conversation", "search_conversations", "list_spaces", "delete_doc", "browser_tabs"} {
		if code, _ := w.callWith(token, name, map[string]any{}); code != 404 {
			t.Fatal(name, code)
		}
	}
	if code, out := w.callWith(token, "write_doc", doc(w.shared, "Drafts/a.md")); code != 200 {
		t.Fatal(code, out)
	}
	if code, out := w.callWith(token, "ask_question", map[string]any{"text": "What next?"}); code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := w.callWith(token, "write_doc", doc(w.shared, "Drafts/b.md")); code != 404 {
		t.Fatal(code)
	}
	w.exec("UPDATE conversation_children SET round=2,question='' WHERE id=?", id)
	if code, _ := w.callWith(token, "write_doc", doc(w.shared, "Drafts/c.md")); code != 404 {
		t.Fatal(code)
	}
	token = "Bearer " + w.tools.ChildCapability(conversation, 90001, 2)
	w.exec("DELETE FROM space_members WHERE user_id=? AND space_id=?", w.alice, w.shared)
	if code, _ := w.callWith(token, "write_doc", doc(w.shared, "Drafts/d.md")); code != 404 {
		t.Fatal(code)
	}
}

func TestChildToolsStayOffExternalSurfaces(t *testing.T) {
	w := newWorld(t)
	w.tools.SetConversations(conversations.New(w.db, nil))
	names := map[string]bool{}
	for _, d := range Definitions() {
		names[d.Name] = d.NoToken && d.NoMCP && d.ConversationOnly && !d.OnComputers()
	}
	for _, name := range []string{"open_conversation", "wait_conversations", "read_child_conversation", "send_conversation", "stop_conversation", "rename_conversation", "adopt_conversation", "conclude_conversation", "answer_question", "ask_question"} {
		if !names[name] {
			t.Error(name)
		}
		for _, caller := range []Caller{{Token: "test"}, {CLI: true}, {OnComputer: true}} {
			caller.User, caller.Workspace, caller.Conversation = w.alice, w.one, w.aliceConv
			if _, err := w.tools.Call(t.Context(), caller, name, json.RawMessage("{}")); err == nil {
				t.Fatal(name)
			}
		}
	}
}

func TestRunInputsHeaderIsStrict(t *testing.T) {
	for header, want := range map[string]string{
		"":                                       "[]",
		"7":                                      "[7]",
		"7, 9":                                   "[7 9]",
		"7,":                                     "[]",
		"0":                                      "[]",
		"-3":                                     "[]",
		"7,x":                                    "[]",
		"1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16": "[1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16]",
		"1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17": "[]",
	} {
		if got := fmt.Sprint(append([]int64{}, runInputs(header)...)); got != want {
			t.Errorf("%q: %s, want %s", header, got, want)
		}
	}
}

func TestChildToolWithoutRunInputsIsRefused(t *testing.T) {
	w := newWorld(t)
	svc := conversations.New(w.db, nil)
	w.tools.SetConversations(svc)
	for _, header := range []string{"", "x", "123"} {
		r := httptest.NewRequest(http.MethodPost, "/tools/open_conversation", strings.NewReader(`{"key":"a","title":"A","prompt":"p"}`))
		r.Header.Set("Authorization", "Bearer "+w.capability(w.aliceConv))
		if header != "" {
			r.Header.Set(RunInputsHeader, header)
		}
		rec := httptest.NewRecorder()
		w.tools.ServeHTTP(rec, r)
		if rec.Code == http.StatusOK {
			t.Fatal(header, rec.Body.String())
		}
	}
}
