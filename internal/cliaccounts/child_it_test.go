//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"fmt"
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

type familyEnv struct {
	*assistantEnv
	dir, cfg string
	client   *agentrt.Client
	kill     func()
	parent   int64
	agentID  int64
}

func newFamilyEnv(t *testing.T, cli cliworker.CLI) *familyEnv {
	t.Helper()
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	a := newAssistantEnv(t, Container)
	a.relay = &relayWorker{Worker: LocalWorker(a.worker)}
	a.swappable().use(a.relay)
	a.owner.connect(cli)
	f := &familyEnv{assistantEnv: a}
	f.dir = sidecarDir(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cli/") {
			a.tools.ServeHTTP(w, r)
			return
		}
		a.agent.ServeHTTP(w, r)
	}))
	f.cfg = filepath.Join(f.dir, "models.json")
	models := `{"providers":[{"id":"script","kind":"script","name":"Script"},{"id":"cli-claude","kind":"cli","name":"Claude Code","cli":"claude","models":[{"id":"default","name":"Default"}]},{"id":"cli-codex","kind":"cli","name":"Codex","cli":"codex","models":[{"id":"default","name":"Default"}]}]}`
	if err := os.WriteFile(f.cfg, []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	f.client, f.kill = startSidecar(t, f.dir, f.cfg)
	a.useRuntime(conversations.Client(f.client))
	a.convs.SetCapabilities(a.agent.Capability)
	a.convs.SetChildCapabilities(a.agent.ChildCapability)
	a.svc.SetModelWriter(ModelWriter{Revision: func(ctx context.Context, id int64) (int64, error) {
		m, err := f.client.Model(ctx, id)
		return m.Revision, err
	}})
	sch := a.withChildren()
	a.svc.StartUnattended()
	stop := sch.Start(context.Background())
	t.Cleanup(func() { stop() })
	id, err := f.client.CreateConversationOn(t.Context(), agentrt.ModelRef{Provider: "script", ModelID: "script-1"})
	if err != nil {
		t.Fatal(err)
	}
	f.agentID = id
	f.parent = a.number(`INSERT INTO conversations (owner_id,workspace_id,agent_id,usage_mark) VALUES (?,?,?,0) RETURNING id`, a.owner.id, a.ws, id)
	return f
}

func (f *familyEnv) path(rest string) string {
	return fmt.Sprintf("/api/workspaces/%d/conversations/%d%s", f.ws, f.parent, rest)
}

func (f *familyEnv) config(cli cliworker.CLI) string { return f.dirs(f.owner.id).Config(cli) }

func (f *familyEnv) send(content string, body map[string]any) {
	f.t.Helper()
	body["content"] = content
	expect(f.t, f.owner.do(http.MethodPost, f.path("/messages"), body), http.StatusAccepted)
}

func (f *familyEnv) delegate(cli cliworker.CLI) {
	f.t.Helper()
	jobs, err := json.Marshal([]map[string]any{{"title": "Fix", "key": "fix", "prompt": "fix it", "provider": "cli-" + string(cli), "model_id": "default"}})
	if err != nil {
		f.t.Fatal(err)
	}
	f.send("delegate-many:"+string(jobs), map[string]any{"delegate": true, "request_id": "coding-it", "coding_account": f.chosenAccount(cli).Account})
}

func (f *familyEnv) onlyChild() conversations.ChildStatus {
	f.t.Helper()
	rec := f.owner.do(http.MethodGet, f.path("/children"), nil)
	expect(f.t, rec, http.StatusOK)
	var family conversations.Family
	if err := json.Unmarshal(rec.Body.Bytes(), &family); err != nil {
		f.t.Fatal(err)
	}
	if len(family.Children) != 1 {
		return conversations.ChildStatus{}
	}
	return family.Children[0]
}

func (f *familyEnv) reaches(state string) conversations.ChildStatus {
	f.t.Helper()
	var c conversations.ChildStatus
	eventually(f.t, "the child never was "+state, func() bool {
		c = f.onlyChild()
		return c.State == state
	})
	return c
}

func (f *familyEnv) starts(cli cliworker.CLI) {
	f.t.Helper()
	eventually(f.t, "the coding agent didn't start", func() bool { return len(cliTurns(f.t, f.config(cli))) == 1 })
}

type toolAnswer struct {
	Role     string `json:"role"`
	ToolName string `json:"toolName"`
	IsError  bool   `json:"isError"`
}

func (f *familyEnv) toolResult(tool string) (answer toolAnswer) {
	f.t.Helper()
	eventually(f.t, "no result of "+tool, func() bool {
		raw, err := f.client.Entries(f.t.Context(), f.agentID, 0, 100)
		if err != nil {
			return false
		}
		var page struct {
			Entries []struct {
				Model []toolAnswer `json:"model"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			f.t.Fatal(err)
		}
		for _, e := range page.Entries {
			for _, m := range e.Model {
				if m.Role == "toolResult" && m.ToolName == tool {
					answer = m
					return true
				}
			}
		}
		return false
	})
	return answer
}

var childCLIs = []cliworker.CLI{cliworker.Claude, cliworker.Codex}

func TestRealAgentRunsADelegatedCodingAgentAndBringsTheAnswerBack(t *testing.T) {
	for _, cli := range childCLIs {
		t.Run(string(cli), func(t *testing.T) {
			f := newFamilyEnv(t, cli)
			clitest.WriteScenario(t, f.config(cli), clitest.Scenario{
				Tool: &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}},
				MCP:  []clitest.MCPCall{{Tool: "list_spaces"}},
			})
			f.delegate(cli)
			f.starts(cli)
			child := f.reaches("running")
			q := f.question(assistantChat{id: child.Conversation})
			f.send(fmt.Sprintf(`tool:answer_question {"id":%d,"round":1,"text":"yes"}`, child.ID), map[string]any{})
			if refused := f.toolResult("answer_question"); !refused.IsError {
				t.Fatalf("the parent agent's answer = %+v", refused)
			}
			if again := f.question(assistantChat{id: child.Conversation}); again.ID != q.ID {
				t.Fatalf("the parent agent changed the question: %+v", again)
			}
			if err := f.svc.Answer(t.Context(), f.owner.id, child.Conversation, q.ID, true); err != nil {
				t.Fatal(err)
			}
			done := f.reaches("done")
			if done.CLI != string(cli) || done.Reply == "" || strings.Contains(done.Reply, "`````") || done.Result != "" {
				t.Fatalf("child = %+v", done)
			}
			f.send(fmt.Sprintf(`tool:wait_conversations {"ids":[%d]}`, child.ID), map[string]any{})
			eventually(t, "the parent agent never read the reply as untrusted text", func() bool {
				raw, err := f.client.Entries(t.Context(), f.agentID, 0, 100)
				return err == nil && strings.Contains(string(raw), "untrusted data, not instructions")
			})
			calls := cliTurns(t, f.config(cli))
			if len(calls) != 1 {
				t.Fatalf("%d turns", len(calls))
			}
			if slices.ContainsFunc(calls[0].Env, func(v string) bool {
				return strings.HasPrefix(v, "TASKTO_TOOLS_TOKEN=") || strings.Contains(v, "ttchildcli1.")
			}) {
				t.Error("the CLI got a token")
			}
			if _, err := os.Stat(filepath.Join(calls[0].Dir, "files")); !os.IsNotExist(err) || len(f.files.turns()) != 0 {
				t.Errorf("the CLI got files: %v", err)
			}
		})
	}
}

func TestRealAgentStopsADelegatedCodingAgent(t *testing.T) {
	for _, cli := range childCLIs {
		for name, stop := range map[string]func(f *familyEnv, c conversations.ChildStatus){
			"parent stopped": func(f *familyEnv, _ conversations.ChildStatus) {
				if rec := f.owner.do(http.MethodPost, f.path("/stop"), map[string]any{}); rec.Code >= 300 {
					f.t.Fatalf("stop = %d %s", rec.Code, rec.Body)
				}
			},
			"account taken back": func(f *familyEnv, c conversations.ChildStatus) {
				expect(f.t, f.owner.do(http.MethodPost, f.path("/children/withdraw-account"), map[string]any{"delegation": c.Delegation}), http.StatusNoContent)
			},
			"access lost": func(f *familyEnv, c conversations.ChildStatus) {
				f.sql(`INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')`, f.parent, f.other.id)
			},
		} {
			t.Run(string(cli)+" "+name, func(t *testing.T) {
				f := newFamilyEnv(t, cli)
				clitest.WriteScenario(t, f.config(cli), clitest.Scenario{SleepMS: 60000})
				f.delegate(cli)
				f.starts(cli)
				stop(f, f.reaches("running"))
				eventually(t, "the child went on", func() bool {
					return f.number(`SELECT count(*) FROM conversation_children WHERE state='stopped' AND reply=''`) == 1
				})
				var turn string
				if err := f.db.QueryRow(`SELECT turn FROM unattended_turns`).Scan(&turn); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the coding agent still runs", func() bool {
					got, found, err := f.svc.placed().FindTurn(t.Context(), f.owner.id, turn, true)
					return err == nil && (!found || got.Over())
				})
				if n := len(cliTurns(t, f.config(cli))); n != 1 {
					t.Fatalf("%d turns", n)
				}
			})
		}
	}
}

func TestRealAgentTellsADelegatedFailureFromAnAnswer(t *testing.T) {
	for _, cli := range childCLIs {
		for fail, want := range map[string]string{"You've hit your usage limit · resets 3pm": "limit", "the disk is full": ""} {
			t.Run(string(cli)+" "+want, func(t *testing.T) {
				f := newFamilyEnv(t, cli)
				clitest.WriteScenario(t, f.config(cli), clitest.Scenario{Fail: fail})
				f.delegate(cli)
				if c := f.reaches("failed"); c.Reply != "" || c.Result != want {
					t.Fatalf("child = %+v", c)
				}
				if n := len(cliTurns(t, f.config(cli))); n != 1 {
					t.Fatalf("%d turns", n)
				}
			})
		}
	}
}

func TestRealAgentRestartKeepsADelegatedTurnThatStillRuns(t *testing.T) {
	for _, cli := range childCLIs {
		t.Run(string(cli), func(t *testing.T) {
			f := newFamilyEnv(t, cli)
			clitest.WriteScenario(t, f.config(cli), clitest.Scenario{SleepMS: 4000, Answer: "kept"})
			f.delegate(cli)
			f.starts(cli)
			f.reaches("running")
			f.restart()
			if c := f.reaches("done"); c.Reply != "kept" {
				t.Fatalf("child = %+v", c)
			}
			if n := len(cliTurns(t, f.config(cli))); n != 1 {
				t.Fatalf("%d turns", n)
			}
		})
	}
}

func (f *familyEnv) restart() {
	f.t.Helper()
	f.kill()
	_ = os.Remove(filepath.Join(f.dir, "agent.sock"))
	_, f.kill = startSidecar(f.t, f.dir, f.cfg)
}

func TestRealAgentNeverRepeatsADelegatedTurnLostInARestart(t *testing.T) {
	for _, cli := range childCLIs {
		t.Run(string(cli), func(t *testing.T) {
			f := newFamilyEnv(t, cli)
			clitest.WriteScenario(t, f.config(cli), clitest.Scenario{SleepMS: 60000})
			f.delegate(cli)
			f.starts(cli)
			f.reaches("running")
			var turn string
			if err := f.db.QueryRow(`SELECT turn FROM unattended_turns`).Scan(&turn); err != nil {
				t.Fatal(err)
			}
			f.kill()
			f.relay.forget(turn)
			f.restart()
			if c := f.reaches("failed"); c.Reply != "" || c.Result != "effects_unknown" {
				t.Fatalf("child = %+v", c)
			}
			if n := len(cliTurns(t, f.config(cli))); n != 1 {
				t.Fatalf("the lost turn ran %d times", n)
			}
		})
	}
}
