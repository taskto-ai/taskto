package server

import (
	"fmt"
	"strings"
	"testing"
)

func (s *stack) grantedAssistant(grant map[string]any) string {
	s.t.Helper()
	code, made := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "scoped", "assistant": grant})
	if code != 201 {
		s.t.Fatalf("%d %v", code, made)
	}
	return made["token"].(string)
}

func batchItems(keys ...string) []any {
	var out []any
	for _, k := range keys {
		out = append(out, map[string]any{"key": k, "title": "Job " + k, "prompt": "do " + k})
	}
	return out
}

func (s *stack) managedAudit(action string) int64 {
	return s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_conversation_managed' AND json_extract(details,'$.action')=?", action)
}

func TestAssistantBatchNeedsItsGrants(t *testing.T) {
	s, rt := assistantStack(t)
	blocked := s.grantedAssistant(map[string]any{"open": "blocked", "change": true, "host": "client.example"})
	frozen := s.grantedAssistant(map[string]any{"open": "automatic", "change": false, "host": "client.example"})
	checkAssistantTools(t, s.assistantSession(blocked), map[string]bool{"open_conversations": false, "wait_conversations": true, "rename_conversation": true, "conclude_conversation": true})
	checkAssistantTools(t, s.assistantSession(frozen), map[string]bool{"open_conversations": true, "wait_conversations": false, "rename_conversation": false, "conclude_conversation": false})
	s.toolOK(frozen, "open_conversations", map[string]any{"conversations": batchItems("a")})
	if rt.made != 1 || s.managedAudit("rename_conversation")+s.managedAudit("conclude_conversation") != 0 {
		t.Fatal("refusals acted or were audited")
	}
}

func TestAssistantBatchRefusesBadShapes(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	many := batchItems("a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k")
	cycle := batchItems("a", "b")
	cycle[0].(map[string]any)["depends_on"] = []any{"b"}
	cycle[1].(map[string]any)["depends_on"] = []any{"a"}
	self := batchItems("a")
	self[0].(map[string]any)["depends_on"] = []any{"a"}
	unknown := batchItems("a")
	unknown[0].(map[string]any)["depends_on"] = []any{"zzz"}
	twice := batchItems("a", "a")
	overlap := batchItems("a", "b")
	overlap[0].(map[string]any)["folder"] = "out"
	overlap[1].(map[string]any)["folder"] = "out/inner"
	escape := batchItems("a")
	escape[0].(map[string]any)["folder"] = "../out"
	for name, items := range map[string][]any{"empty": {}, "over ten": many, "cycle": cycle, "self": self, "unknown": unknown, "duplicate": twice, "folders": overlap, "escape": escape} {
		if _, refused, _ := s.tool(raw, "open_conversations", map[string]any{"conversations": items}); !refused {
			t.Fatal(name, "was accepted")
		}
	}
	if rt.made != 0 || s.scalar("SELECT count(*) FROM assistant_batches")+s.managedAudit("open_conversations") != 0 {
		t.Fatal("a refused batch left rows")
	}
	ten := s.toolOK(raw, "open_conversations", map[string]any{"conversations": many[:10]})
	if len(ten["conversations"].([]any)) != 10 || rt.made != 10 {
		t.Fatal(ten)
	}
}

func TestAssistantBatchAutomaticHonoursDependencies(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	items := batchItems("a", "b", "c")
	items[2].(map[string]any)["depends_on"] = []any{"a", "b"}
	items[2].(map[string]any)["done_when"] = "the report exists"
	items[0].(map[string]any)["folder"] = "out/a"
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	if len(rt.inputs) != 3 || s.managedAudit("open_conversations") != 1 {
		t.Fatal(out, len(rt.inputs))
	}
	if !strings.Contains(rt.inputs[0].Content, `folder "out/a"`) || !strings.Contains(rt.inputs[2].Content, "Done when: the report exists") {
		t.Fatal(rt.inputs)
	}
	list := out["conversations"].([]any)
	ids := []any{list[0].(map[string]any)["conversation_id"], list[1].(map[string]any)["conversation_id"], list[2].(map[string]any)["conversation_id"]}
	if got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": ids}); got["state"] != "done" {
		t.Fatal(got)
	}
	if got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": ids[:1], "first": true}); got["state"] != "done" || len(rt.inputs) != 3 {
		t.Fatal(got)
	}
}

func TestAssistantBatchAskIsOneRequest(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("ask")
	items := batchItems("a", "b")
	result := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	req := id(result["request_id"])
	path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
	if result["state"] != "pending" || rt.made != 0 || s.managedAudit("open_conversations") != 0 {
		t.Fatal(result)
	}
	code, inbox := s.browser(s.alice.cookie, "GET", fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
	if code != 200 {
		t.Fatalf("%d %v", code, inbox)
	}
	params := inbox["notifications"].([]any)[0].(map[string]any)["params"].(map[string]any)
	if params["batch"] != "2" || params["title"] != "Job a, Job b" {
		t.Fatal(params)
	}
	accept := map[string]any{"accept": true}
	if code, _ := s.api(raw, "POST", path, accept); code != 403 {
		t.Fatal(code)
	}
	if code, _ := s.browser(s.bob.cookie, "POST", path, accept); code != 404 || rt.made != 0 {
		t.Fatal(code)
	}
	if code, body := s.browser(s.alice.cookie, "POST", path, accept); code != 204 {
		t.Fatalf("%d %v", code, body)
	}
	if code, _ := s.browser(s.alice.cookie, "POST", path, accept); code != 404 || rt.made != 2 {
		t.Fatal(code, rt.made)
	}
	if s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided' AND json_extract(details,'$.accepted')=1 AND json_extract(details,'$.conversations')=2") != 1 {
		t.Fatal("decision audit")
	}
	state := s.toolOK(raw, "conversation_request", map[string]any{"request_id": req})
	list := state["conversations"].([]any)
	if state["state"] != "started" || len(list) != 2 || list[0].(map[string]any)["conversation_id"] == nil {
		t.Fatal(state)
	}
}

func TestAssistantBatchAskDeclinedStartsNothing(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("ask")
	req := id(s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a", "b")})["request_id"])
	path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
	if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": false}); code != 204 {
		t.Fatal(code)
	}
	if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": true}); code != 404 || rt.made != 0 {
		t.Fatal(code)
	}
	if s.scalar("SELECT count(*) FROM assistant_batches WHERE state='closed'") != 1 {
		t.Fatal("batch left open")
	}
	s.exec("UPDATE access_tokens SET scope_revision='new'")
	if _, refused, _ := s.tool(raw, "conversation_request", map[string]any{"request_id": req}); !refused {
		t.Fatal("status survived a scope change")
	}
}

func TestAssistantRenameAndConcludeStaySameToken(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	sibling, _ := s.makeAssistant("automatic")
	started := s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a")})
	conv := id(started["conversations"].([]any)[0].(map[string]any)["conversation_id"])
	foreign := s.conversation(s.one, s.bob.id, 777, "bob's")
	mine := s.conversation(s.one, s.alice.id, 778, "alice's own")
	for _, target := range []int64{foreign, mine, conv + 1000} {
		for name, args := range map[string]map[string]any{
			"rename_conversation":   {"conversation_id": target, "title": "stolen"},
			"conclude_conversation": {"conversation_id": target},
			"wait_conversations":    {"conversation_ids": []any{target}},
		} {
			if _, refused, _ := s.tool(raw, name, args); !refused {
				t.Fatal(name, "reached", target)
			}
		}
	}
	for name, args := range map[string]map[string]any{
		"rename_conversation":   {"conversation_id": conv, "title": "stolen"},
		"conclude_conversation": {"conversation_id": conv},
		"wait_conversations":    {"conversation_ids": []any{conv}},
	} {
		if _, refused, _ := s.tool(sibling, name, args); !refused {
			t.Fatal(name, "worked from another token")
		}
	}
	if s.managedAudit("rename_conversation")+s.managedAudit("conclude_conversation") != 0 || s.scalar("SELECT count(*) FROM conversations WHERE title='stolen'") != 0 {
		t.Fatal("refusals changed or audited")
	}
	if got := s.toolOK(raw, "rename_conversation", map[string]any{"conversation_id": conv, "title": "Better"}); got["state"] != "renamed" {
		t.Fatal(got)
	}
	if s.scalar("SELECT count(*) FROM conversations WHERE id=? AND title='Better'", conv) != 1 || s.managedAudit("rename_conversation") != 1 {
		t.Fatal("rename or audit missing")
	}
	if got := s.toolOK(raw, "conclude_conversation", map[string]any{"conversation_id": conv}); got["state"] != "concluded" || s.managedAudit("conclude_conversation") != 1 {
		t.Fatal(got)
	}
	before := len(rt.inputs)
	for name, args := range map[string]map[string]any{
		"send_message":          {"conversation_id": conv, "prompt": "more"},
		"rename_conversation":   {"conversation_id": conv, "title": "again"},
		"conclude_conversation": {"conversation_id": conv},
	} {
		if _, refused, _ := s.tool(raw, name, args); !refused {
			t.Fatal(name, "worked after conclusion")
		}
	}
	if len(rt.inputs) != before || s.managedAudit("conclude_conversation") != 1 {
		t.Fatal("a concluded conversation changed")
	}
}

func TestAssistantBatchDependentWaitsForItsPrerequisites(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	items := batchItems("a", "c")
	items[1].(map[string]any)["depends_on"] = []any{"a"}
	rt.hold = true
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	list := out["conversations"].([]any)
	if len(rt.inputs) != 1 || list[1].(map[string]any)["state"] != "queued" {
		t.Fatal(out, len(rt.inputs))
	}
	first := list[0].(map[string]any)["conversation_id"]
	got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{first}})
	if got["state"] != "running" || len(rt.inputs) != 1 {
		t.Fatal(got)
	}
	rt.hold = false
	got = s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{first}})
	if got["state"] != "done" || len(rt.inputs) != 2 {
		t.Fatal(got, len(rt.inputs))
	}
}

func TestAssistantBatchSkipsDependentsOfAFailure(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	items := batchItems("a", "c")
	items[1].(map[string]any)["depends_on"] = []any{"a"}
	rt.outcome = "unanswered"
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	if len(rt.inputs) != 1 || out["conversations"].([]any)[1].(map[string]any)["state"] != "failed" {
		t.Fatal(out, len(rt.inputs))
	}
}
