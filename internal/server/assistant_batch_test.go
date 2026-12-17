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
	if s.scalar("SELECT count(*) FROM assistant_batches")+s.scalar("SELECT count(*) FROM assistant_batch_items") != 0 {
		t.Fatal("declined batch kept")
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
	rt.hold.Store(true)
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
	rt.hold.Store(false)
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

func TestAssistantBatchRequestShowsEveryItem(t *testing.T) {
	s, _ := assistantStack(t)
	raw, _ := s.makeAssistant("ask")
	items := batchItems("a", "b", "c", "d", "e", "f", "g", "h", "i", "j")
	items[0].(map[string]any)["prompt"] = strings.Repeat("long ", 800)
	items[9].(map[string]any)["depends_on"] = []any{"a"}
	s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	code, inbox := s.browser(s.alice.cookie, "GET", fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
	if code != 200 {
		t.Fatal(code)
	}
	params := inbox["notifications"].([]any)[0].(map[string]any)["params"].(map[string]any)
	for _, k := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		if !strings.Contains(params["prompt"].(string), "["+k+"]") || !strings.Contains(params["title"].(string), "Job "+k) {
			t.Fatal("item missing from the request", k, params)
		}
	}
	if !strings.Contains(params["prompt"].(string), "(after a)") || len(params["prompt"].(string)) > 4000 {
		t.Fatal(params["prompt"])
	}
}

func TestAssistantBatchStorageIsBounded(t *testing.T) {
	s, _ := assistantStack(t)
	raw, made := s.makeAssistant("ask")
	count := func() int64 {
		return s.scalar("SELECT count(*) FROM assistant_batches") + s.scalar("SELECT count(*) FROM assistant_batch_items")
	}
	for range 5 {
		req := id(s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a", "b")})["request_id"])
		path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
		if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": false}); code != 204 {
			t.Fatal(code)
		}
	}
	if count() != 0 {
		t.Fatal("declined requests left rows")
	}
	s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a")})
	s.exec("DELETE FROM assistant_starts WHERE conversation_id IS NULL")
	if count() != 0 {
		t.Fatal("expired request left rows")
	}
	s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a")})
	s.exec("UPDATE access_tokens SET scope_revision='new' WHERE id=?", id(made["id"]))
	if count() != 0 {
		t.Fatal("invalidated request left rows")
	}
}

func TestAssistantBatchKeepsNoPromptOnceStarted(t *testing.T) {
	s, _ := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a", "b")})
	if s.scalar("SELECT count(*) FROM assistant_batch_items WHERE prompt<>''") != 0 {
		t.Fatal("prompts kept after start")
	}
}

func TestAssistantBatchPollReportsDependentsItStarted(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	items := batchItems("a", "b")
	items[1].(map[string]any)["depends_on"] = []any{"a"}
	rt.hold.Store(true)
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	first := out["conversations"].([]any)[0].(map[string]any)["conversation_id"]
	rt.hold.Store(false)
	rt.holdOnly.Store(2)
	got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{first}})
	list := got["conversations"].([]any)
	if got["state"] != "running" || len(list) != 2 || list[1].(map[string]any)["conversation_id"] == nil || len(rt.inputs) != 2 {
		t.Fatal(got)
	}
	rt.holdOnly.Store(0)
	if got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{first}}); got["state"] != "done" {
		t.Fatal(got)
	}
}

func TestAssistantBatchRefusesConcludedIdsAndRacingSends(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a", "b")})
	list := out["conversations"].([]any)
	a, b := list[0].(map[string]any)["conversation_id"], list[1].(map[string]any)["conversation_id"]
	s.toolOK(raw, "conclude_conversation", map[string]any{"conversation_id": a})
	before := len(rt.inputs)
	if _, refused, _ := s.tool(raw, "wait_conversations", map[string]any{"conversation_ids": []any{a}}); !refused {
		t.Fatal("waited on a concluded conversation")
	}
	rt.onModel = func() { s.exec("UPDATE assistant_starts SET concluded=1 WHERE conversation_id=?", id(b)) }
	if _, refused, _ := s.tool(raw, "send_message", map[string]any{"conversation_id": b, "prompt": "late"}); !refused || len(rt.inputs) != before {
		t.Fatal("a send raced a conclusion")
	}
}

func TestAssistantBatchQueuedDependentNeverStartsAfterGrantLoss(t *testing.T) {
	for _, loss := range []string{"scope", "expired", "revoked", "disabled", "membership"} {
		s, rt := assistantStack(t)
		raw, made := s.makeAssistant("ask")
		items := batchItems("a", "b")
		items[1].(map[string]any)["depends_on"] = []any{"a"}
		req := id(s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})["request_id"])
		rt.hold.Store(true)
		path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
		if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": true}); code != 204 || len(rt.inputs) != 1 {
			t.Fatal(loss, code, len(rt.inputs))
		}
		first := id(s.toolOK(raw, "conversation_request", map[string]any{"request_id": req})["conversations"].([]any)[0].(map[string]any)["conversation_id"])
		token := id(made["id"])
		switch loss {
		case "scope":
			s.exec("UPDATE access_tokens SET scope_revision='new' WHERE id=?", token)
		case "expired":
			s.exec("UPDATE access_tokens SET expires_at='2000-01-01T00:00:00.000Z' WHERE id=?", token)
		case "revoked":
			s.exec("DELETE FROM access_tokens WHERE id=?", token)
		case "disabled":
			s.exec("UPDATE users SET disabled_at='2026-01-01' WHERE id=?", s.alice.id)
		case "membership":
			s.exec("DELETE FROM memberships WHERE user_id=? AND workspace_id=?", s.alice.id, s.one)
		}
		rt.hold.Store(false)
		if _, refused, _ := s.tool(raw, "wait_conversations", map[string]any{"conversation_ids": []any{first}}); !refused && loss != "scope" || len(rt.inputs) != 1 {
			t.Fatal(loss, "started a dependent after the grant was lost", len(rt.inputs))
		}
	}
}

func TestAssistantBatchSiblingGoneDoesNotFailAPoll(t *testing.T) {
	s, _ := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a", "b")})
	list := out["conversations"].([]any)
	a, b := list[0].(map[string]any)["conversation_id"], list[1].(map[string]any)["conversation_id"]
	s.exec("UPDATE conversations SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=?", id(b))
	got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{a}})
	states := map[float64]any{}
	for _, c := range got["conversations"].([]any) {
		states[c.(map[string]any)["conversation_id"].(float64)] = c.(map[string]any)["state"]
	}
	if got["state"] != "done" || states[id2f(b)] != "gone" {
		t.Fatal(got)
	}
	if _, refused, _ := s.tool(raw, "wait_conversations", map[string]any{"conversation_ids": []any{b}}); !refused {
		t.Fatal("an explicit gone id was accepted")
	}
}

func id2f(v any) float64 { return v.(float64) }

func TestAssistantBatchCapIgnoresExpiredRequests(t *testing.T) {
	s, _ := assistantStack(t)
	raw, made := s.makeAssistant("ask")
	token := id(made["id"])
	s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("a")})
	s.exec("UPDATE assistant_starts SET expires_at='2000-01-01T00:00:00.000Z' WHERE token_id=?", token)
	revision := s.scalar("SELECT count(*) FROM assistant_batches")
	for range 99 {
		s.exec("INSERT INTO assistant_batches(token_id,revision,state) SELECT id,scope_revision,'open' FROM access_tokens WHERE id=?", token)
	}
	if revision != 1 || s.scalar("SELECT count(*) FROM assistant_batches") != 100 {
		t.Fatal("setup")
	}
	s.toolOK(raw, "open_conversations", map[string]any{"conversations": batchItems("b")})
	if s.scalar("SELECT count(*) FROM assistant_batches WHERE token_id=?", token) != 100 {
		t.Fatal("expired request still counted")
	}
	if _, refused, _ := s.tool(raw, "open_conversations", map[string]any{"conversations": batchItems("c")}); !refused {
		t.Fatal("cap not enforced")
	}
}
