package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

func (s *stack) decideAssistant(cookie string, request int64, accept bool) (int, map[string]any) {
	return s.browser(cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, request), map[string]any{"accept": accept})
}

func cliAssistant(open string) map[string]any {
	return map[string]any{"open": open, "change": true, "host": "client.example", "cli": "ask"}
}

func cliPrompt() map[string]any {
	return map[string]any{"prompt": "fix it", "title": "A job", "provider": "cli-claude", "model": "default"}
}

func TestAnAutomaticAssistantStillAsksForEachCodingCLI(t *testing.T) {
	s, rt := assistantStack(t)
	raw := s.grantedAssistant(cliAssistant("automatic"))
	checkAssistantTools(t, s.assistantSession(raw), map[string]bool{"open_conversation": true, "conversation_request": true})
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "text"})
	if rt.made != 1 || rt.inputs[0].Capability != "" {
		t.Fatalf("a text conversation: %d made, %+v", rt.made, rt.inputs)
	}
	rt.model = &agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"}
	policy := agentPolicyBody(0, func(b map[string]any) { b["denied_classes"] = []string{"destructive"} })
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.agentPolicyPath(s.one), policy); code != http.StatusOK {
		t.Fatalf("policy = %d %v", code, reply)
	}
	var requests []int64
	for range 2 {
		out := s.toolOK(raw, "open_conversation", cliPrompt())
		if out["state"] != "pending" || out["conversation_id"] != nil {
			t.Fatalf("asked = %v", out)
		}
		requests = append(requests, id(out["request_id"]))
	}
	if rt.made != 1 || len(rt.inputs) != 1 {
		t.Fatal("a coding CLI started before its owner accepted")
	}
	code, inbox := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
	if code != http.StatusOK || len(inbox["notifications"].([]any)) != 2 {
		t.Fatalf("inbox = %d %v", code, inbox)
	}
	if p := inbox["notifications"].([]any)[0].(map[string]any)["params"].(map[string]any); p["provider"] != "cli-claude" || p["prompt"] != "fix it" {
		t.Fatalf("the inbox shows %v", p)
	}
	if code, body := s.decideAssistant(s.alice.cookie, requests[0], true); code != http.StatusNoContent {
		t.Fatalf("accept = %d %v", code, body)
	}
	if !slices.Contains(rt.inputs[1].DeniedClasses, "destructive") {
		t.Fatalf("the sidecar isn't told the denied classes: %+v", rt.inputs[1])
	}
	if rt.made != 2 || len(rt.inputs) != 2 || rt.inputs[1].Capability != "cli-of-claude" {
		t.Fatalf("%d made, inputs %+v", rt.made, rt.inputs)
	}
	if got := s.toolOK(raw, "conversation_request", map[string]any{"request_id": requests[1]}); got["state"] != "pending" {
		t.Fatalf("accepting one accepted the other: %v", got)
	}
	conversation := id(s.toolOK(raw, "conversation_request", map[string]any{"request_id": requests[0]})["conversation_id"])
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "more"})
	if len(rt.inputs) != 3 || rt.inputs[2].Capability != "cli-of-claude" {
		t.Fatalf("a follow-up = %+v", rt.inputs)
	}
}

func TestAnotherTokenOrPersonGetsTheOneAnswerAboutACodingCLI(t *testing.T) {
	s, rt := assistantStack(t)
	raw := s.grantedAssistant(cliAssistant("ask"))
	rt.model = &agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"}
	waiting := id(s.toolOK(raw, "open_conversation", cliPrompt())["request_id"])
	accepted := id(s.toolOK(raw, "open_conversation", cliPrompt())["request_id"])
	if code, body := s.decideAssistant(s.alice.cookie, accepted, true); code != http.StatusNoContent {
		t.Fatalf("accept = %d %v", code, body)
	}
	conversation := id(s.toolOK(raw, "conversation_request", map[string]any{"request_id": accepted})["conversation_id"])
	other := s.grantedAssistant(cliAssistant("ask"))
	const missing = 987654
	for name, args := range map[string][2]map[string]any{
		"conversation_request": {{"request_id": waiting}, {"request_id": missing}},
		"send_message":         {{"conversation_id": conversation, "prompt": "x"}, {"conversation_id": missing, "prompt": "x"}},
		"stop_conversation":    {{"conversation_id": conversation}, {"conversation_id": missing}},
		"wait_conversation":    {{"conversation_id": conversation}, {"conversation_id": missing}},
	} {
		code, refused, text := s.tool(other, name, args[0])
		wantCode, wantRefused, want := s.tool(other, name, args[1])
		if !refused || !wantRefused || code != wantCode || text != want {
			t.Errorf("%s: another token's = %d %v %q, a missing one = %d %v %q", name, code, refused, text, wantCode, wantRefused, want)
		}
	}
	code, mine := s.decideAssistant(s.bob.cookie, waiting, true)
	wantCode, none := s.decideAssistant(s.bob.cookie, missing, true)
	if code != http.StatusNotFound || code != wantCode || fmt.Sprint(mine) != fmt.Sprint(none) {
		t.Fatalf("another person's decision = %d %v, a missing request = %d %v", code, mine, wantCode, none)
	}
	if len(rt.inputs) != 1 || rt.aborted != 0 {
		t.Fatal("another token acted")
	}
}

func TestABatchAndATokenWithoutTheSwitchNeverReachACodingCLI(t *testing.T) {
	s, rt := assistantStack(t)
	rt.model = &agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"}
	item := cliPrompt()
	item["key"] = "a"
	for _, open := range []string{"ask", "automatic"} {
		on := s.grantedAssistant(cliAssistant(open))
		if _, refused, text := s.tool(on, "open_conversations", map[string]any{"conversations": []any{item}}); !refused {
			t.Errorf("a batch of coding CLIs (%s) = %s", open, text)
		}
		off := s.grantedAssistant(map[string]any{"open": open, "change": true, "host": "client.example", "cli": "off"})
		if _, refused, text := s.tool(off, "open_conversation", cliPrompt()); !refused {
			t.Errorf("without the switch (%s) = %s", open, text)
		}
	}
	automatic := s.grantedAssistant(cliAssistant("automatic"))
	if _, refused, text := s.tool(automatic, "open_conversation", map[string]any{"prompt": "on the default"}); !refused {
		t.Errorf("a default model that is a coding CLI started: %s", text)
	}
	if len(rt.inputs) != 0 || s.scalar("SELECT count(*) FROM assistant_starts WHERE state='pending'") != 0 {
		t.Fatalf("inputs %+v", rt.inputs)
	}
	if n := s.scalar("SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.cli') IS NOT NULL"); n != 3 {
		t.Fatalf("%d tokens store the switch, want the three that have it on", n)
	}
	if n := s.scalar("SELECT count(*) FROM audit_events WHERE action='access_token_created' AND json_extract(details,'$.cli')='ask'"); n != 3 {
		t.Fatalf("%d token events say ask", n)
	}
	code, reply := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "x", "assistant": map[string]any{"open": "ask", "host": "client.example", "cli": "automatic"}})
	if code != http.StatusBadRequest {
		t.Fatalf("cli automatic = %d %v", code, reply)
	}
}

func TestARefusedCodingCLILeavesItsRequestPending(t *testing.T) {
	s, rt := assistantStack(t)
	raw := s.grantedAssistant(cliAssistant("ask"))
	rt.model = &agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"}
	request := id(s.toolOK(raw, "open_conversation", cliPrompt())["request_id"])
	rt.cliRefusal = apierr.New(http.StatusConflict, apierr.CodeAssistantCLIBusy, "busy")
	code, body := s.decideAssistant(s.alice.cookie, request, true)
	if code != http.StatusConflict || body["code"] != string(apierr.CodeAssistantCLIBusy) {
		t.Fatalf("accept = %d %v", code, body)
	}
	if got := s.toolOK(raw, "conversation_request", map[string]any{"request_id": request}); got["state"] != "pending" {
		t.Fatalf("after the refusal = %v", got)
	}
	if n := s.scalar("SELECT count(*) FROM conversations"); n != 0 || len(rt.inputs) != 0 {
		t.Fatalf("%d conversations, inputs %+v", n, rt.inputs)
	}
	if _, refused, text := s.tool(raw, "open_conversation", cliPrompt()); !refused || !strings.Contains(text, string(apierr.CodeAssistantCLIBusy)) {
		t.Fatalf("the assistant is told %q", text)
	}
	rt.cliRefusal = nil
	if code, body := s.decideAssistant(s.alice.cookie, request, true); code != http.StatusNoContent {
		t.Fatalf("accept again = %d %v", code, body)
	}
}

func TestACodingCLITakesNoAttachments(t *testing.T) {
	s, rt := attachStack(t)
	file := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	raw := s.grantedAssistant(attachGrant(cliAssistant("automatic")))
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "text", "attachments": []any{file}})
	rt.model = &agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"}
	with := func(args map[string]any) map[string]any {
		args["attachments"] = []any{file}
		return args
	}
	if _, refused, text := s.tool(raw, "open_conversation", with(cliPrompt())); !refused || !strings.Contains(text, "a coding CLI can't open attachments") {
		t.Fatalf("a request with a file = %s", text)
	}
	if n := s.scalar("SELECT count(*) FROM assistant_starts WHERE state='pending'"); n != 0 {
		t.Fatalf("%d requests reached the owner", n)
	}
	request := id(s.toolOK(raw, "open_conversation", cliPrompt())["request_id"])
	if code, body := s.decideAssistant(s.alice.cookie, request, true); code != http.StatusNoContent {
		t.Fatalf("accept = %d %v", code, body)
	}
	conversation := s.toolOK(raw, "conversation_request", map[string]any{"request_id": request})["conversation_id"]
	sent := len(rt.inputs)
	if _, refused, text := s.tool(raw, "send_message", with(map[string]any{"conversation_id": conversation, "prompt": "more"})); !refused || !strings.Contains(text, "a coding CLI can't open attachments") {
		t.Fatalf("a message with a file = %s", text)
	}
	if len(rt.inputs) != sent {
		t.Fatalf("a message was sent: %+v", rt.inputs)
	}
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "more"})
}
