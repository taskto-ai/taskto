package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

type creatingRuntime struct{ conversations.Runtime }

func (creatingRuntime) CreateConversationOn(context.Context, agentrt.ModelRef) (int64, error) {
	return 4242, nil
}

func preferencesPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/chat-preferences", ws)
}

func TestAChatStartedAllowingEverythingByDefaultStillAsksForAMandatoryClass(t *testing.T) {
	var tools *agenttools.Service
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		convs := conversations.New(sqlDB, func(context.Context) (conversations.Runtime, error) { return creatingRuntime{}, nil })
		convs.SetPolicy(agentpolicy.New(sqlDB))
		o.Conversations = convs
		tools = agenttools.New(agenttools.Options{
			DB: sqlDB, Access: access.New(sqlDB, nil), Policy: agentpolicy.New(sqlDB), Approvals: toolapproval.NewStore(sqlDB, time.Now),
		})
	})
	policytest.PutApprovals(t, agentpolicy.New(s.db), s.one, s.alice.id, nil, []string{"write"}, "owner_may")
	if code, body := s.browser(s.bob.cookie, http.MethodPut, preferencesPath(s.one), map[string]any{"cli_permissions": "allow_all"}); code != http.StatusOK {
		t.Fatalf("save = %d %v", code, body)
	}
	code, made := s.browser(s.bob.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/conversations", s.one), map[string]any{"defaults": "all"})
	if code != http.StatusCreated || made["cli_permissions"] != "allow_all" {
		t.Fatalf("create = %d %v", code, made)
	}
	args, err := json.Marshal(map[string]any{"space_id": s.bob.private, "name": "Unasked"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tools.CallContent(context.Background(), agenttools.Caller{Workspace: s.one, User: s.bob.id, Conversation: id(made["id"]), Chat: true}, "create_board", args)
	var refused *agenttools.Refusal
	if !errors.As(err, &refused) || refused.Code != apierr.CodeAgentToolApproval {
		t.Fatalf("a mandatory class answered %v, want a question", err)
	}
	if n := s.scalar(`SELECT count(*) FROM boards WHERE name = 'Unasked'`); n != 0 {
		t.Fatal("the call ran without an approval")
	}
}

func TestExportHoldsOnlyTheCallersOwnChatPreferencesOfThatWorkspace(t *testing.T) {
	s := exportStack(t, nil, nil)
	const file = "chat-preferences.json"
	if _, there := unzip(t, s.export(s.alice.cookie, s.one))[file]; there {
		t.Fatal("an export with nothing saved has the file")
	}
	for _, c := range []struct {
		cookie string
		ws     int64
		effort string
	}{{s.alice.cookie, s.one, "high"}, {s.alice.cookie, s.two, "low"}, {s.bob.cookie, s.one, "medium"}} {
		if code, body := s.browser(c.cookie, http.MethodPut, preferencesPath(c.ws), map[string]any{"effort": c.effort, "agent_activity": "hidden"}); code != http.StatusOK {
			t.Fatalf("save = %d %v", code, body)
		}
	}
	for cookie, effort := range map[string]string{s.alice.cookie: "high", s.bob.cookie: "medium"} {
		text := string(unzip(t, s.export(cookie, s.one))[file])
		if !strings.Contains(text, effort) || !strings.Contains(text, "hidden") || !strings.Contains(text, `"cli_permissions"`) {
			t.Fatalf("the export holds %q, want effort %s", text, effort)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM chat_preferences`); n != 3 {
		t.Fatalf("%d rows, want one per membership", n)
	}
}
