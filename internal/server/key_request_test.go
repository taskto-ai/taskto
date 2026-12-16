package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/vault"
)

func TestPrivateKeyRequest(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var tools *agenttools.Service
	s := newStackWith(t, func(o *Options) { o.Auth.Key = key; tools = o.Tools })
	logs := captureSlog(t)
	probe := "synthetic request canary for a private key"
	id := s.conversation(s.one, s.bob.id, 810, "test")
	path := fmt.Sprintf("/api/workspaces/%d/conversations/%d/key-request", s.one, id)
	caller := agenttools.Caller{Workspace: s.one, User: s.bob.id, Conversation: id}
	args := json.RawMessage(`{"name":"SERVICE","purpose":"Use the test service","where_to_get":"Account settings"}`)
	ask := func() (vault.Card, chan string) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		t.Cleanup(cancel)
		done := make(chan string, 1)
		go func() {
			out, err := tools.Call(ctx, caller, "request_secret", args)
			if err != nil {
				done <- err.Error()
				return
			}
			done <- string(out)
		}()
		for ctx.Err() == nil {
			r := s.request(http.MethodGet, path, nil, sameOrigin(s.bob.cookie))
			if r.Code == 204 {
				time.Sleep(time.Millisecond)
				continue
			}
			var card vault.Card
			if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(r.Body.Bytes(), &card) != nil || card.ID == "" || card.Name != "SERVICE" || card.Purpose == "" || card.Where == "" {
				t.Fatalf("card status %d", r.Code)
			}
			return card, done
		}
		t.Fatal("no request")
		return vault.Card{}, nil
	}
	answer := func(cookie, req string, cancel bool, want int) {
		body := map[string]any{"id": req, "cancel": cancel, "value": probe}
		r := s.request(http.MethodPost, path, body, sameOrigin(cookie))
		if r.Code != want || strings.Contains(r.Body.String(), probe) {
			t.Fatalf("answer status %d, want %d", r.Code, want)
		}
	}
	card, done := ask()
	if r := s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie)); r.Code != 204 {
		t.Fatal("visible to admin")
	}
	answer(s.alice.cookie, card.ID, false, 404)
	token, _ := s.newToken(s.bob.cookie, s.one, "no cards")
	if code, _ := s.api(token, http.MethodGet, path, nil); code != 403 {
		t.Fatalf("token status %d", code)
	}
	answer(s.bob.cookie, card.ID, true, 204)
	if result := <-done; result != "key not saved" || s.scalar("SELECT count(*) FROM personal_keys") != 0 {
		t.Fatal("cancel failed")
	}
	next, done := ask()
	answer(s.bob.cookie, card.ID, false, 404)
	answer(s.bob.cookie, next.ID, false, 204)
	if result := <-done; result != `{"name":"SERVICE"}` {
		t.Fatal("unexpected tool result")
	}
	answer(s.bob.cookie, next.ID, false, 404)
	if s.scalar("SELECT count(*) FROM personal_keys WHERE user_id=? AND name='SERVICE'", s.bob.id) != 1 {
		t.Fatal("missing personal key")
	}
	s.exec("DELETE FROM personal_keys")
	last, _ := ask()
	s.hooks.BeforeBegin(func() {
		s.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'viewer')", id, s.alice.id)
	})
	answer(s.bob.cookie, last.ID, false, 404)
	if s.scalar("SELECT count(*) FROM personal_keys") != 0 {
		t.Fatal("saved after sharing")
	}
	if s.scalar("SELECT count(*) FROM conversations WHERE instr(title,?)>0", probe) != 0 || strings.Contains(logs.String(), probe) {
		t.Fatal("canary leaked")
	}
	audittest.NoSecrets(t, s.db, map[string]string{"key": probe})
}

func TestRequestSecretIsPrivateOnly(t *testing.T) {
	var tools *agenttools.Service
	s := newStackWith(t, func(o *Options) { tools = o.Tools })
	id := s.conversation(s.one, s.bob.id, 811, "test")
	args := json.RawMessage(`{"name":"SERVICE","purpose":"Use service","where_to_get":"Account settings"}`)
	for _, c := range []agenttools.Caller{
		{Workspace: s.one, User: s.bob.id, Conversation: id, OnComputer: true},
		{Workspace: s.one, User: s.bob.id, Conversation: id, Token: "client"},
		{Workspace: s.one, User: s.alice.id, Conversation: id},
		{Workspace: s.two, User: s.bob.id, Conversation: id},
	} {
		if _, err := tools.Call(t.Context(), c, "request_secret", args); err == nil {
			t.Fatal("accepted outside private owner turn")
		}
	}
}
