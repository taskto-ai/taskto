package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/usageprices"
)

type assistantRuntime struct {
	tokenTranscript
	busy          bool
	made, aborted int64
	inputs        []agentrt.Input
	onModel       func()
	onSubmit      func(agentrt.Input)
	onAbort       func()
	down          bool
	model         *agentrt.ModelRef
	submitErr     error
	hold          atomic.Bool
	holdOnly      atomic.Int64
	outcome       string
	keepEntries   bool
	cliRefusal    error
	accounts      []conversations.AssistantAccount
	switched      []agentrt.ModelRef
}

func (rt *assistantRuntime) SetModel(_ context.Context, _, _ int64, m agentrt.ModelRef) (int64, error) {
	rt.switched = append(rt.switched, m)
	rt.model = &m
	return 2, nil
}

func (rt *assistantRuntime) AssistantAccounts(context.Context, conversations.Principal) ([]conversations.AssistantAccount, error) {
	return rt.accounts, nil
}

func (rt *assistantRuntime) AdmitAssistantCLI(context.Context, conversations.Principal, agentrt.ModelRef, bool) error {
	return rt.cliRefusal
}
func (rt *assistantRuntime) CreateConversationOn(context.Context, agentrt.ModelRef) (int64, error) {
	rt.made++
	return 900 + rt.made, nil
}
func (rt *assistantRuntime) Model(context.Context, int64) (agentrt.ModelState, error) {
	if rt.onModel != nil {
		rt.onModel()
	}
	if rt.model != nil {
		return agentrt.ModelState{ModelRef: *rt.model, Revision: 1}, nil
	}
	return agentrt.ModelState{ModelRef: agentrt.ModelRef{Provider: "test", ModelID: "small"}, Revision: 1}, nil
}
func (rt *assistantRuntime) Submit(_ context.Context, _ int64, in agentrt.Input) (int64, error) {
	if rt.onSubmit != nil {
		rt.onSubmit(in)
	}
	if rt.submitErr != nil {
		return 0, rt.submitErr
	}
	rt.inputs = append(rt.inputs, in)
	return int64(len(rt.inputs)), nil
}
func (rt *assistantRuntime) Wait(ctx context.Context, sub int64) (agentrt.Settled, error) {
	if rt.hold.Load() || rt.holdOnly.Load() != 0 && rt.holdOnly.Load() == sub {
		<-ctx.Done()
		return agentrt.Settled{}, ctx.Err()
	}
	if rt.outcome != "" {
		return agentrt.Settled{Status: rt.outcome}, nil
	}
	return agentrt.Settled{Status: "done"}, nil
}
func (rt *assistantRuntime) Entries(context.Context, int64, int64, int) (json.RawMessage, error) {
	if rt.keepEntries {
		entries := []map[string]any{}
		for i, in := range rt.inputs {
			if in.Entry != nil {
				entries = append(entries, map[string]any{"id": i + 1, "kind": in.Entry.Kind, "data": in.Entry.Data})
			}
		}
		return json.Marshal(map[string]any{"entries": entries})
	}
	return json.RawMessage(`{"entries":[]}`), nil
}
func (rt *assistantRuntime) Abort(_ context.Context, id int64) error {
	if rt.onAbort != nil {
		rt.onAbort()
	}
	rt.aborted = id
	return nil
}

func assistantStack(t *testing.T) (*stack, *assistantRuntime) {
	return assistantStackLimited(t, nil)
}

func assistantStackLimited(t *testing.T, turns *instancelimits.Counter) (*stack, *assistantRuntime) {
	return assistantStackWith(t, turns, func(*conversations.Service) {})
}

func assistantStackWith(t *testing.T, turns *instancelimits.Counter, change func(*conversations.Service)) (*stack, *assistantRuntime) {
	rt := &assistantRuntime{}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		svc := conversations.New(db, func(context.Context) (conversations.Runtime, error) {
			if rt.down {
				return nil, errors.New("runtime unavailable")
			}
			return rt, nil
		})
		svc.SetCapabilities(func(int64, int64) string { return "must-not-pass" })
		svc.SetAssistantTurns(o.Tools.AssistantTurn)
		svc.SetPolicy(policytest.Recording(db))
		svc.SetAssistantCLIs(rt, func(p conversations.Principal) string { return "cli-of-" + p.Assistant.CLI })
		svc.SetBudgets(budgets.LimitTurns(budgets.New(db, usageprices.New(db)), turns))
		change(svc)
		o.Conversations = svc
		o.Routines = routines.New(db)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
		o.Tools.SetConversations(svc)
		o.Search.SetConversations(svc)
		key, err := serverkey.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		o.Notifications, err = notifications.New(t.Context(), db, access.New(db, nil), notifications.Options{Key: key})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close(context.Background()) })
	})
	return s, rt
}

func (s *stack) makeAssistant(mode string) (string, map[string]any) {
	s.t.Helper()
	code, made := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "writer", "read_conversations": true, "assistant": map[string]any{"open": mode, "change": true, "host": "client.example"}})
	if code != 201 {
		s.t.Fatalf("%d %v", code, made)
	}
	return made["token"].(string), made
}

func TestAnAssistantRequestOfATokenPastTheCapIsNotShownInTheInbox(t *testing.T) {
	var notifier *notifications.Service
	rt := &assistantRuntime{}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		svc := conversations.New(db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
		svc.SetCapabilities(func(int64, int64) string { return "" })
		svc.SetPolicy(policytest.Recording(db))
		svc.SetBudgets(budgets.New(db, usageprices.New(db)))
		o.Conversations = svc
		o.Tools.SetConversations(svc)
		o.Search.SetConversations(svc)
		key, err := serverkey.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		o.Notifications, err = notifications.New(t.Context(), db, access.New(db, nil), notifications.Options{Key: key})
		if err != nil {
			t.Fatal(err)
		}
		notifier = o.Notifications
		t.Cleanup(func() { _ = svc.Close(context.Background()) })
	})
	raw, made := s.makeAssistant("ask")
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "review me", "title": "A task"})
	inbox := func() int {
		t.Helper()
		code, items := s.browser(s.alice.cookie, "GET", fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
		if code != 200 {
			t.Fatalf("%d %v", code, items)
		}
		n := 0
		for _, item := range items["notifications"].([]any) {
			if item.(map[string]any)["kind"] == "assistant_request" {
				n++
			}
		}
		return n
	}
	notifier.SetTokenCap(func() time.Duration { return 30 * 24 * time.Hour })
	if inbox() != 1 {
		t.Fatal("a token within the cap hid its request")
	}
	s.ageToken(made, 40)
	if inbox() != 0 {
		t.Fatal("a token past the cap still shows its request")
	}
	notifier.SetTokenCap(func() time.Duration { return 0 })
	if inbox() != 1 {
		t.Fatal("with no cap the request is hidden")
	}
}

func TestAssistantAskAcceptAndFollowUp(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("ask")
	session := s.assistantSession(raw)
	checkAssistantTools(t, session, map[string]bool{"open_conversation": true, "conversation_request": true, "wait_conversation": true, "send_message": true, "stop_conversation": true, "read_conversation": true, "list_conversations": true, "search_conversations": true})
	result := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "review me", "title": "A task", "effort": "high"})
	req := id(result["request_id"])
	path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
	accept := map[string]any{"accept": true}
	if result["state"] != "pending" || rt.made != 0 {
		t.Fatal(result)
	}
	code, items := s.browser(s.alice.cookie, "GET", fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
	if code != 200 {
		t.Fatalf("%d %v", code, items)
	}
	item := items["notifications"].([]any)[0].(map[string]any)
	if item["kind"] != "assistant_request" || item["params"].(map[string]any)["prompt"] != "review me" {
		t.Fatal(item)
	}
	if code, _ := s.api(raw, "POST", path, accept); code != 403 {
		t.Fatal(code)
	}
	if code, _ := s.browser(s.bob.cookie, "POST", path, accept); code != 404 {
		t.Fatal(code)
	}
	if rt.made != 0 || s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided'") != 0 {
		t.Fatal("started or audited refusal")
	}
	if code, body := s.browser(s.alice.cookie, "POST", path, accept); code != 204 {
		t.Fatalf("%d %v", code, body)
	}
	if code, _ := s.browser(s.alice.cookie, "POST", path, accept); code != 404 {
		t.Fatal(code)
	}
	if s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided' AND json_extract(details,'$.accepted')=1") != 1 {
		t.Fatal("decision audit")
	}
	state := s.toolOK(raw, "conversation_request", map[string]any{"request_id": req})
	conv := id(state["conversation_id"])
	if rt.made != 1 || len(rt.inputs) != 1 || rt.inputs[0].Content != "review me" || rt.inputs[0].Effort != "high" || rt.inputs[0].Capability != "" || rt.inputs[0].Today == "" {
		t.Fatal(rt.inputs)
	}
	args := map[string]any{"conversation_id": conv}
	if got := s.toolOK(raw, "wait_conversation", args); got["state"] != "done" {
		t.Fatal(got)
	}
	if got := s.toolOK(raw, "read_conversation", args); !strings.Contains(got["content"].(string), "zanzibar") {
		t.Fatal(got)
	}
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "again"})
	s.toolOK(raw, "stop_conversation", args)
	if rt.aborted != 901 || len(rt.inputs) != 2 || rt.inputs[1].Capability != "" || rt.inputs[1].Today == "" {
		t.Fatal(rt.inputs)
	}
	other, _ := s.makeAssistant("automatic")
	if _, refused, _ := s.tool(other, "stop_conversation", args); !refused {
		t.Fatal("sibling stopped")
	}
	s.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'viewer')", conv, s.bob.id)
	if _, refused, _ := s.tool(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "leak"}); !refused {
		t.Fatal("posted into share")
	}
}

func TestAssistantAskCannotOutliveGrant(t *testing.T) {
	s, rt := assistantStack(t)
	for _, tc := range []string{"scope", "revoked", "expired", "declined", "disabled", "membership"} {
		raw, made := s.makeAssistant("ask")
		req := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "wait"})["request_id"])
		path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
		token := id(made["id"])
		switch tc {
		case "scope":
			s.exec("UPDATE access_tokens SET scope_revision='new' WHERE id=?", token)
		case "revoked":
			s.exec("DELETE FROM access_tokens WHERE id=?", token)
		case "expired":
			s.exec("UPDATE access_tokens SET expires_at='2000-01-01T00:00:00.000Z' WHERE id=?", token)
		case "disabled":
			s.exec("UPDATE users SET disabled_at='2026-01-01' WHERE id=?", s.alice.id)
		case "membership":
			s.exec("DELETE FROM memberships WHERE user_id=? AND workspace_id=?", s.alice.id, s.one)
		case "declined":
			if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": false}); code != 204 {
				t.Fatal(code)
			}
		}
		if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": true}); code < 400 || rt.made != 0 {
			t.Fatalf("%s %d", tc, code)
		}
		if tc == "disabled" {
			s.exec("UPDATE users SET disabled_at=NULL WHERE id=?", s.alice.id)
		}
	}
}

func TestAssistantAutomaticChecksAgainBeforeSubmission(t *testing.T) {
	s, rt := assistantStack(t)
	raw, made := s.makeAssistant("automatic")
	started := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})
	if started["state"] != "started" || len(rt.inputs) != 1 {
		t.Fatal(started)
	}
	rt.onModel = func() { s.exec("DELETE FROM access_tokens WHERE id=?", id(made["id"])) }
	if _, refused, _ := s.tool(raw, "send_message", map[string]any{"conversation_id": started["conversation_id"], "prompt": "stale"}); !refused || len(rt.inputs) != 1 {
		t.Fatal("sent after revocation")
	}
}

func (rt *assistantRuntime) Busy(context.Context, int64) (bool, error) { return rt.busy, nil }

func TestAssistantCannotInheritToolsWhenOwnerTakesOver(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	started := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})
	conv := id(started["conversation_id"])
	if _, err := conversations.PrincipalOf(t.Context(), s.db, conv); err == nil {
		t.Fatal("assistant turn has tools")
	}
	send := func() {
		code, body := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/conversations/%d/messages", s.one, conv), map[string]any{"content": "owner message"})
		if code != 202 {
			t.Fatalf("owner send %d %v", code, body)
		}
	}
	rt.busy = true
	send()
	if rt.inputs[1].Capability != "" {
		t.Fatal("issued tools while external message was running")
	}
	rt.busy = false
	send()
	if rt.inputs[2].Capability == "" {
		t.Fatal("owner tools not restored")
	}
	if _, err := conversations.PrincipalOf(t.Context(), s.db, conv); err != nil {
		t.Fatal(err)
	}
	if _, refused, _ := s.tool(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "inherit tools"}); !refused || len(rt.inputs) != 3 {
		t.Fatal("assistant reused owner tools")
	}
}

func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := &bytes.Buffer{}
	logger, output, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(output)
		log.SetFlags(flags)
	})
	return logs
}

func TestAnAssistantApprovalWhoseBrowserLeftIsNotLogged(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("ask")
	req := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "review me"})["request_id"])
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	rt.onSubmit = func(agentrt.Input) { leave() }
	rt.submitErr = context.Canceled
	logs := captureWarnings(t)
	rec := s.request("POST", fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req), map[string]any{"accept": true},
		sameOrigin(s.alice.cookie), func(r *http.Request) { *r = *r.WithContext(ctx) })
	if ctx.Err() == nil || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("an approval whose browser left while it started answered %d, want 503", rec.Code)
	}
	if got := logs.String(); strings.Contains(got, "starting a conversation an assistant asked for") {
		t.Fatalf("the log says %q for a browser that left, want nothing", got)
	}
}

func TestAssistantAskApprovalSurvivesAFailedStart(t *testing.T) {
	for _, failure := range []string{"runtime unavailable", "submission refused"} {
		t.Run(failure, func(t *testing.T) {
			s, rt := assistantStack(t)
			raw, _ := s.makeAssistant("ask")
			req := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "review me"})["request_id"])
			path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
			accept := map[string]any{"accept": true}
			conversationsBefore := s.scalar("SELECT count(*) FROM conversations")
			nextID := s.scalar("SELECT id FROM next_conversation")
			rt.down = failure == "runtime unavailable"
			if failure == "submission refused" {
				rt.submitErr = errors.New("submit refused")
				nextID++
			}
			logs := captureWarnings(t)
			if code, _ := s.browser(s.alice.cookie, "POST", path, accept); code != 503 {
				t.Fatalf("failed start answered %d, want 503", code)
			}
			if got := logs.String(); !strings.Contains(got, fmt.Sprintf("request=%d", req)) || !strings.Contains(got, "err=") || strings.Contains(got, "review me") {
				t.Fatalf("the log says %q, want why the start failed and never its prompt", got)
			}
			if got := s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided'"); got != 0 {
				t.Fatalf("%d decision events for a start that did not happen", got)
			}
			if s.scalar("SELECT count(*) FROM assistant_starts WHERE id=? AND state='pending' AND request IS NOT NULL AND conversation_id IS NULL", req) != 1 {
				t.Fatal("the request did not stay pending with its prompt")
			}
			if got := s.scalar("SELECT count(*) FROM conversations"); got != conversationsBefore {
				t.Fatalf("%d conversations, want %d: a conversation was left behind", got, conversationsBefore)
			}
			if got := s.scalar("SELECT id FROM next_conversation"); got != nextID {
				t.Fatalf("the next conversation's id is %d, want %d: the undone one's is retired", got, nextID)
			}
			rt.down, rt.submitErr = false, nil
			if code, body := s.browser(s.alice.cookie, "POST", path, accept); code != 204 {
				t.Fatalf("retry %d %v", code, body)
			}
			if len(rt.inputs) != 1 || rt.inputs[0].Content != "review me" {
				t.Fatalf("inputs %+v", rt.inputs)
			}
			if got := s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided' AND json_extract(details,'$.accepted')=1"); got != 1 {
				t.Fatalf("%d accepted events after the retry, want 1", got)
			}
			state := s.toolOK(raw, "conversation_request", map[string]any{"request_id": req})
			if state["state"] != "started" || id(state["conversation_id"]) == 0 {
				t.Fatal(state)
			}
			if code, _ := s.browser(s.alice.cookie, "POST", path, accept); code != 404 {
				t.Fatalf("second accept %d, want 404", code)
			}
		})
	}
}
