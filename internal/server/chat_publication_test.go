package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/serverkey"
)

type chatHistory struct {
	conversations.Runtime
	entries string
	during  func()
}

func (h *chatHistory) Entries(_ context.Context, _, _ int64, _ int) (json.RawMessage, error) {
	if h.during != nil {
		f := h.during
		h.during = nil
		f()
	}
	return json.RawMessage(`{"entries":[` + h.entries + `]}`), nil
}

const chatInput = `{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"question"}]}`
const chatAnswer = `{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"answer"}]}]}`

func chatStack(t *testing.T) (*stack, *chatHistory, string) {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &chatHistory{entries: chatInput}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicOrigin
		o.Conversations = conversations.New(db, func(context.Context) (conversations.Runtime, error) { return h, nil })
	})
	id := s.conversation(s.one, s.alice.id, 55, "secret title")
	s.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'participant')", id, s.bob.id)
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	return s, h, fmt.Sprintf("/api/workspaces/%d/conversations/%d/publication", s.one, id)
}

func (s *stack) chatCall(method, url string, body any, status int) map[string]any {
	s.t.Helper()
	code, got := s.browser(s.alice.cookie, method, url, body)
	if code != status {
		s.t.Fatalf("%s %s: status %d, code %v", method, url, code, got["code"])
	}
	return got
}

func (s *stack) chatProof(url string, version int) map[string]any {
	s.t.Helper()
	preview := s.chatCall("POST", url+"/preview", map[string]any{"version": version}, 200)
	return map[string]any{"proof": preview["proof"], "version": version}
}

func TestConversationSnapshotLifecycle(t *testing.T) {
	s, h, url := chatStack(t)
	proof := s.chatProof(url, 0)
	s.chatCall("PUT", url, map[string]any{"messages": []string{"injected"}}, 400)
	s.chatCall("PUT", url, map[string]any{"proof": "forged"}, 409)
	h.entries += "," + chatAnswer
	s.chatCall("PUT", url, proof, 409)
	h.entries = chatInput
	s.chatCall("PUT", url, proof, 204)
	link := s.chatCall("GET", url, nil, 200)
	token := strings.TrimPrefix(link["url"].(string), publicOrigin+"/p/")
	h.entries += "," + chatAnswer
	rec := s.read(token)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "question") || strings.Contains(rec.Body.String(), "answer") || strings.Contains(rec.Body.String(), "secret") {
		t.Fatal("snapshot was not frozen or exposed its title")
	}
	for _, r := range []http.Header{rec.Header(), s.request("GET", "/p/"+token, nil).Header()} {
		if r.Get("Cache-Control") != "no-store" || !strings.Contains(r.Get("X-Robots-Tag"), "noindex") || r.Get("Referrer-Policy") != "no-referrer" {
			t.Fatal("missing privacy headers")
		}
	}
	update := s.chatProof(url, 1)
	s.chatCall("PUT", url, update, 204)
	if rec := s.read(token); rec.Code != 200 || !strings.Contains(rec.Body.String(), "answer") {
		t.Fatal("update was not visible on same URL")
	}
	stale := s.chatProof(url, 2)
	s.setPublicLinks(s.alice.cookie, s.one, "off")
	s.gone(token)
	s.chatCall("PUT", url, stale, 403)
	s.chatCall("DELETE", url, map[string]int{"version": 2}, 204)
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	s.gone(token)
	s.chatCall("PUT", url, stale, 409)
	s.chatCall("PUT", url, proof, 409)
	if s.scalar("SELECT count(*) FROM conversation_publications WHERE messages IS NOT NULL OR token_hash IS NOT NULL OR token_sealed IS NOT NULL") != 0 {
		t.Fatal("withdrawal retained data")
	}
	for _, action := range []string{"conversation_published", "conversation_republished", "conversation_withdrawn"} {
		if s.scalar("SELECT count(*) FROM audit_events WHERE action=? AND target_type='conversation' AND actor_id=?", action, s.alice.id) != 1 {
			t.Fatalf("missing audit %s", action)
		}
	}
	s.chatCall("PUT", url, s.chatProof(url, 3), 204)
	s.gone(token)
}

func TestConversationPublicationChecksOwnershipAndAdminAgain(t *testing.T) {
	s, h, url := chatStack(t)
	for _, role := range []string{"member", "admin"} {
		s.exec("UPDATE memberships SET role=? WHERE workspace_id=? AND user_id=?", role, s.one, s.bob.id)
		for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
			target := url
			if method == "POST" {
				target += "/preview"
			}
			status, _ := s.browser(s.bob.cookie, method, target, map[string]int{"version": 0})
			if role == "member" && status != 403 || role == "admin" && status != 404 {
				t.Fatalf("%s %s as participant answered %d", role, method, status)
			}
		}
	}
	other := strings.Replace(url, fmt.Sprintf("/workspaces/%d/", s.one), fmt.Sprintf("/workspaces/%d/", s.two), 1)
	s.chatCall("GET", other, nil, 404)
	token, _ := s.newToken(s.alice.cookie, s.one, "client")
	if status, _ := s.api(token, "GET", url, nil); status != 403 {
		t.Fatalf("bearer token %d", status)
	}
	proof := s.chatProof(url, 0)
	changeRole := func(role string) {
		s.exec("UPDATE memberships SET role=? WHERE workspace_id=? AND user_id=?", role, s.one, s.alice.id)
	}
	h.during = func() { changeRole("member") }
	s.chatCall("PUT", url, proof, 403)
	changeRole("admin")
	h.during = func() { s.setPublicLinks(s.alice.cookie, s.one, "off") }
	s.chatCall("PUT", url, proof, 403)
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	s.chatCall("PUT", url, proof, 204)
	public := strings.TrimPrefix(s.chatCall("GET", url, nil, 200)["url"].(string), publicOrigin+"/p/")
	changeRole("member")
	s.gone(public)
	changeRole("admin")
	s.exec("UPDATE conversations SET trashed_at=unixepoch() WHERE agent_id=55")
	s.gone(public)
	s.exec("UPDATE conversations SET trashed_at=NULL WHERE agent_id=55")
	if rec := s.read(public); rec.Code != 200 {
		t.Fatalf("restored conversation's snapshot answered %d", rec.Code)
	}
	s.exec("DELETE FROM conversations WHERE agent_id=55")
	s.gone(public)
}

func TestConversationPreviewAllowsOnlyOwnerRequestsAndFinalText(t *testing.T) {
	s, h, url := chatStack(t)
	h.entries = chatInput + `,
 {"id":2,"kind":"taskto.note","data":{"text":"secret note"},"model":[{"role":"user","content":"secret"}]},
 {"id":3,"kind":"taskto.input","data":{"v":1,"author":1,"text":"typed"},"model":[{"role":"user","content":"secret expanded input"}]},
 {"id":4,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"toolUse","content":[{"type":"text","text":"secret step"}]}]},
 {"id":5,"kind":"pi.tool-result","model":[{"role":"toolResult","content":[{"type":"text","text":"secret tool"}]}]},
 {"id":6,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"thinking","text":"secret reasoning"},{"type":"text","text":"answer","signature":"secret"}]}]},
 {"id":7,"kind":"taskto.input","data":{"v":1,"author":2},"model":[{"role":"user","content":"secret guest"}]},
 {"id":8,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"secret reply"}]}]},
 {"id":9,"kind":"taskto.copy","model":[{"role":"user","content":"secret copy"}]},
 {"id":10,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":[{"type":"text","text":"hello","tasktoSpeaker":"secret name"}]}]},
 {"id":11,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"error","errorMessage":"secret failure","content":[{"type":"text","text":"secret partial"}]}]},
 {"id":12,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"toolCall","name":"secret"},{"type":"text","text":"secret mixed"}]}]},
 {"id":13,"kind":"pi.user","model":[{"role":"user","content":"secret automated"}]},
 {"id":14,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"//secret"}]}`
	s.chatCall("PUT", url, s.chatProof(url, 0), 204)
	link := s.chatCall("GET", url, nil, 200)
	page := s.read(strings.TrimPrefix(link["url"].(string), publicOrigin+"/p/"))
	raw, _ := json.Marshal(decode(page)["messages"])
	if string(raw) != `[{"role":"user","text":"question"},{"role":"user","text":"typed"},{"role":"assistant","text":"answer"},{"role":"user","text":"hello"}]` || strings.Contains(page.Body.String(), "secret") {
		t.Fatalf("unexpected publication %s", raw)
	}
	for _, key := range []string{"files", "attached"} {
		h.entries = strings.Replace(chatInput, `"v":1`, `"v":1,"`+key+`":[{}]`, 1)
		if got := s.chatCall("POST", url+"/preview", map[string]int{"version": 1}, 409); got["code"] != "conversation_private_attachments" {
			t.Fatalf("accepted %s", key)
		}
	}
}
