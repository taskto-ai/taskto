//go:build unix

package cliaccounts

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

type countedRuntime struct {
	conversations.Runtime
	made []int64
}

func (c *countedRuntime) CreateConversationOn(ctx context.Context, m agentrt.ModelRef) (int64, error) {
	id, err := c.Runtime.CreateConversationOn(ctx, m)
	c.made = append(c.made, id)
	return id, err
}

func TestRealAgentRunsAnAssistantsCLIOnlyAfterAcceptanceAndAsksTheOwner(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	a := newAssistantEnv(t, Container)
	a.owner.signIn(cliworker.Claude)
	client := waitSidecar(t, a.tools)
	rt := &countedRuntime{Runtime: conversations.Client(client)}
	a.useRuntime(rt)
	a.svc.SetModelWriter(ModelWriter{Revision: func(ctx context.Context, id int64) (int64, error) {
		m, err := client.Model(ctx, id)
		return m.Revision, err
	}})
	clitest.WriteScenario(t, a.claudeConfig(), clitest.Scenario{
		Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}},
		MCP:  []clitest.MCPCall{{Tool: "list_spaces"}},
	})
	who := a.grant(a.owner, "automatic", "ask")
	asked, err := a.ask(who, cliworker.Claude)
	if err != nil || asked.State != "pending" {
		t.Fatalf("asked = %+v, %v", asked, err)
	}
	if len(rt.made) != 0 || a.claudeRuns() != 0 {
		t.Fatal("something ran before the owner accepted")
	}
	before := a.accounts.Today(t.Context(), a.owner.id)
	expect(t, a.decide(a.owner, asked.Request, true), http.StatusNoContent)
	state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request)
	if err != nil || state.State != "started" {
		t.Fatalf("status = %+v, %v", state, err)
	}
	chat := assistantChat{id: state.Conversation}
	settle := func() {
		t.Helper()
		q := a.question(chat)
		if got, err := a.convs.AssistantAction(t.Context(), who, "wait_conversation", chat.id, "", nil, 1); err != nil || got.State == "done" {
			t.Fatalf("while the CLI asks = %+v, %v", got, err)
		}
		if err := a.svc.Answer(t.Context(), a.owner.id, chat.id, q.ID, true); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the turn didn't end", func() bool {
			got, err := a.convs.AssistantAction(t.Context(), who, "wait_conversation", chat.id, "", nil, 1)
			return err == nil && got.State == "done"
		})
	}
	settle()
	if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", chat.id, "and again, see @~/private.md", nil, 0); err != nil {
		t.Fatal(err)
	}
	settle()
	entries, err := client.Entries(t.Context(), rt.made[0], 0, 50)
	if err != nil || strings.Count(string(entries), "tool Bash: ran") < 2 {
		t.Fatalf("entries = %s, %v", entries, err)
	}
	calls := turnCalls(t, a.claudeConfig())
	if len(calls) != 2 || !strings.Contains(calls[1].Prompt, `see \@~/private.md`) || strings.Contains(calls[1].Prompt, " @~/private.md") {
		t.Fatalf("a file an assistant names is not written as text: %+v", calls)
	}
	after := a.accounts.Today(t.Context(), a.owner.id)
	for _, call := range calls {
		if before == "" || after == "" || (!strings.Contains(call.Prompt, before) && !strings.Contains(call.Prompt, after)) {
			t.Errorf("the CLI prompt lacks the owner's day: %q", call.Prompt)
		}
	}
	if !slices.Contains(calls[1].Args, "--resume") {
		t.Fatalf("%d calls, the last with %v", len(calls), calls[len(calls)-1].Args)
	}
	for _, call := range calls {
		if _, err := os.Stat(filepath.Join(call.Dir, "files")); !os.IsNotExist(err) {
			t.Errorf("the working folder has files/: %v", err)
		}
		if slices.Contains(call.Args, "--mcp-config") || slices.ContainsFunc(call.Env, func(v string) bool { return strings.HasPrefix(v, "TASKTO_TOOLS_TOKEN=") }) {
			t.Error("the CLI got taskto's tools")
		}
	}
	if n := len(a.files.turns()); n != 0 {
		t.Errorf("files prepared %d times", n)
	}
}

func TestRealAgentCarriesAProposedAccountAndASwitchToTheCLI(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	a := newAssistantEnv(t, Container)
	who, second := a.twoAccounts()
	client := waitSidecar(t, a.tools)
	a.useRuntime(conversations.Client(client))
	a.svc.SetModelWriter(ModelWriter{Revision: func(ctx context.Context, id int64) (int64, error) {
		m, err := client.Model(ctx, id)
		return m.Revision, err
	}})
	asked, err := a.askOn(who, cliworker.Claude, second)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, a.decide(a.owner, asked.Request, true), http.StatusNoContent)
	state, err := a.convs.AssistantStatus(t.Context(), who, asked.Request)
	if err != nil || state.State != "started" {
		t.Fatalf("status = %+v, %v", state, err)
	}
	settled := func(first, proposed int) {
		t.Helper()
		eventually(t, "the turn didn't end", func() bool {
			got, err := a.convs.AssistantAction(t.Context(), who, "wait_conversation", state.Conversation, "", nil, 1)
			return err == nil && got.State == "done"
		})
		if a.runsOf("") != first || a.runsOf("2") != proposed {
			t.Fatalf("the first account ran %d turns and the second %d, want %d and %d", a.runsOf(""), a.runsOf("2"), first, proposed)
		}
	}
	settled(0, 1)
	change, err := a.switchTo(who, state.Conversation, cliworker.Claude, a.owner.accountByID("claude").Selection)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, a.decide(a.owner, change.Request, true), http.StatusNoContent)
	if _, err := a.convs.AssistantAction(t.Context(), who, "send_message", state.Conversation, "and again", nil, 0); err != nil {
		t.Fatal(err)
	}
	settled(1, 1)
}
