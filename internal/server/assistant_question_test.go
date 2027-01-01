package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/instancelimits"
)

const (
	answerPrefix  = "Answer from the connected assistant (never a user approval): "
	assistantOnly = "conversation request unavailable or refused"
)

func (s *stack) assistantToken(cookie string, change map[string]any) (string, map[string]any) {
	s.t.Helper()
	grant := map[string]any{"open": "automatic", "change": true, "questions": true, "host": "client.example"}
	for k, v := range change {
		grant[k] = v
	}
	code, made := s.browser(cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "asker", "assistant": grant})
	if code != 201 {
		s.t.Fatalf("%d %v", code, made)
	}
	return made["token"].(string), made
}

func (s *stack) turnTool(capability, name string, args map[string]any) (int, string) {
	s.t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		s.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/tools/"+name, strings.NewReader(string(body)))
	r.Header.Set("Authorization", "Bearer "+capability)
	rec := httptest.NewRecorder()
	s.tools.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func (s *stack) ask(capability, text string) {
	s.t.Helper()
	if code, out := s.turnTool(capability, "ask_question", map[string]any{"text": text}); code != 200 {
		s.t.Fatalf("ask_question = %d %s", code, out)
	}
}

func (s *stack) openAsking(raw string, rt *assistantRuntime) (int64, string) {
	s.t.Helper()
	conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"])
	capability := rt.inputs[len(rt.inputs)-1].Capability
	s.ask(capability, "Which quarter?")
	return conv, capability
}

func (s *stack) refusedAlike(raw, name string, args map[string]any) {
	s.t.Helper()
	code, refused, text := s.tool(raw, name, args)
	if code != 200 || !refused || text != "error: "+assistantOnly {
		s.t.Fatalf("%s(%v) = %d %v %q", name, args, code, refused, text)
	}
}

func (s *stack) waitingQuestions() int64 {
	return s.scalar("SELECT count(*) FROM assistant_starts WHERE question IS NOT NULL")
}

func answerArgs(conv, question any, text string) map[string]any {
	return map[string]any{"conversation_id": conv, "question_id": question, "text": text}
}

func TestAnAssistantsConversationAsksAndIsAnsweredOnce(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	checkAssistantTools(t, s.assistantSession(raw), map[string]bool{"read_question": true, "answer_question": true, "ask_question": false})
	conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"])
	capability := rt.inputs[0].Capability
	if !strings.HasPrefix(capability, fmt.Sprintf("ttassist1.%d.", conv)) || !slices.Equal(rt.inputs[0].OfferedTools, []string{"ask_question"}) || rt.inputs[0].DeniedClasses != nil {
		t.Fatalf("%+v", rt.inputs[0])
	}
	of := map[string]any{"conversation_id": conv}
	s.refusedAlike(raw, "read_question", of)
	if code, out := s.turnTool(capability, "ask_question", map[string]any{"text": "Which quarter?", "options": []string{"Q1", "Q2"}}); code != 200 || !strings.Contains(out, "End this turn now") {
		t.Fatal(code, out)
	}
	if code, _ := s.turnTool(capability, "ask_question", map[string]any{"text": "And which year?"}); code != 400 {
		t.Fatalf("a second question while one waits = %d", code)
	}
	if got := s.toolOK(raw, "wait_conversation", of); got["state"] != "needs_answer" {
		t.Fatal(got)
	}
	q := s.toolOK(raw, "read_question", of)
	if len(q) != 4 || id(q["question_id"]) != 1 || q["text"] != "Which quarter?" || len(q["options"].([]any)) != 2 || q["asked_at"] == "" {
		t.Fatal(q)
	}
	got := s.toolOK(raw, "answer_question", answerArgs(conv, 1, "Q2, please"))
	if len(got) != 2 || got["state"] != "started" || id(got["conversation_id"]) != conv {
		t.Fatal(got)
	}
	if len(rt.inputs) != 2 || rt.inputs[1].Content != answerPrefix+"Q2, please" || rt.inputs[1].Entry != nil || rt.inputs[1].Capability != capability {
		t.Fatalf("%+v", rt.inputs)
	}
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "Q3"))
	if got := s.toolOK(raw, "wait_conversation", of); got["state"] != "done" {
		t.Fatal(got)
	}
	s.ask(capability, "Which year?")
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "late"))
	if q := s.toolOK(raw, "read_question", of); id(q["question_id"]) != 2 || len(q["options"].([]any)) != 0 {
		t.Fatal(q)
	}
	if len(rt.inputs) != 2 || s.managedAudit("answer_question") != 1 {
		t.Fatal("a refused answer started a turn or was audited")
	}
	if n := s.scalar("SELECT count(*) FROM audit_events WHERE details LIKE '%quarter%' OR details LIKE '%Q2%' OR details LIKE '%Q3%'"); n != 0 {
		t.Fatal("an audit event holds a question or an answer")
	}
}

func TestOnlyTheTokenThatOpenedAConversationReadsAndAnswersItsQuestion(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, _ := s.openAsking(raw, rt)
	sibling, _ := s.assistantToken(s.alice.cookie, nil)
	bob, _ := s.assistantToken(s.bob.cookie, map[string]any{"open": "ask"})
	own := s.conversation(s.one, s.alice.id, 7001, "the owner's own chat")
	for who, token := range map[string]string{"sibling": sibling, "another person": bob} {
		t.Run(who, func(t *testing.T) {
			s.refusedAlike(token, "read_question", map[string]any{"conversation_id": conv})
			s.refusedAlike(token, "answer_question", answerArgs(conv, 1, "mine"))
		})
	}
	for _, other := range []int64{own, 987654} {
		s.refusedAlike(raw, "read_question", map[string]any{"conversation_id": other})
		s.refusedAlike(raw, "answer_question", answerArgs(other, 1, "mine"))
	}
	if len(rt.inputs) != 1 || s.waitingQuestions() != 1 || s.managedAudit("answer_question") != 0 {
		t.Fatal("a refused attempt changed something")
	}
	general, _ := s.newToken(s.alice.cookie, s.one, "general")
	checkAssistantTools(t, s.assistantSession(general), map[string]bool{"read_question": false, "answer_question": false, "ask_question": false})
}

func TestAnsweringNeedsBothGrants(t *testing.T) {
	s, rt := assistantStack(t)
	silent, _ := s.assistantToken(s.alice.cookie, map[string]any{"questions": false})
	reader, _ := s.assistantToken(s.alice.cookie, map[string]any{"change": false})
	checkAssistantTools(t, s.assistantSession(silent), map[string]bool{"read_question": false, "answer_question": false})
	checkAssistantTools(t, s.assistantSession(reader), map[string]bool{"read_question": true, "answer_question": false})
	s.toolOK(silent, "open_conversation", map[string]any{"prompt": "start"})
	if in := rt.inputs[0]; in.Capability != "" || in.OfferedTools == nil || len(in.OfferedTools) != 0 {
		t.Fatalf("a token without questions opened a conversation with tools: %+v", in)
	}
	conv, _ := s.openAsking(reader, rt)
	s.toolOK(reader, "read_question", map[string]any{"conversation_id": conv})
	if _, err := s.assistantSession(reader).CallTool(t.Context(), &mcp.CallToolParams{Name: "answer_question", Arguments: answerArgs(conv, 1, "x")}); err == nil || len(rt.inputs) != 2 || s.waitingQuestions() != 1 {
		t.Fatal("answered without the change grant")
	}
}

func TestTwoAnswersAtOnceStartOneTurn(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, _ := s.openAsking(raw, rt)
	var ok atomic.Int64
	var all sync.WaitGroup
	for i := range 8 {
		all.Add(1)
		go func() {
			defer all.Done()
			if _, refused, _ := s.tool(raw, "answer_question", answerArgs(conv, 1, fmt.Sprintf("answer %d", i))); !refused {
				ok.Add(1)
			}
		}()
	}
	all.Wait()
	if ok.Load() != 1 || len(rt.inputs) != 2 || s.managedAudit("answer_question") != 1 {
		t.Fatalf("%d answers accepted, %d inputs", ok.Load(), len(rt.inputs))
	}
}

func TestTheTurnCapabilityRefusesEveryOtherTool(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, map[string]any{"files": true, "routines": true, "shared": true})
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})
	capability := rt.inputs[0].Capability
	names := []string{}
	for _, d := range agenttools.Definitions() {
		names = append(names, d.Name)
	}
	for name := range agenttools.AssistantToolClasses() {
		names = append(names, name)
	}
	for _, name := range names {
		if name == "ask_question" {
			continue
		}
		if code, out := s.turnTool(capability, name, map[string]any{}); code != 404 {
			t.Errorf("%s = %d %s", name, code, out)
		}
	}
	if n := s.scalar("SELECT coalesce(sum(count),0) FROM agent_activity_daily WHERE kind='tool' AND name<>'open_conversation'"); n != 0 {
		t.Fatalf("%d refused calls ran far enough to be counted", n)
	}
}

func TestTheTurnCapabilityIsForOneConversationTokenAndRevision(t *testing.T) {
	s, rt := assistantStack(t)
	raw, made := s.assistantToken(s.alice.cookie, nil)
	first := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "a"})["conversation_id"])
	second := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "b"})["conversation_id"])
	one, two := rt.inputs[0].Capability, rt.inputs[1].Capability
	refused := func(why, capability string) {
		t.Helper()
		if code, _ := s.turnTool(capability, "ask_question", map[string]any{"text": "Which?"}); code < 400 {
			t.Fatalf("%s was accepted", why)
		}
		if s.waitingQuestions() != 0 {
			t.Fatalf("%s stored a question", why)
		}
	}
	mac := one[strings.LastIndex(one, "."):]
	refused("another conversation's", fmt.Sprintf("ttassist1.%d%s", second, mac))
	refused("a cut one", one[:len(one)-2])
	refused("a child's", s.tools.ChildCapability(first, 901, 1))
	refused("an owner's", s.tools.Capability(first, 901))
	r := httptest.NewRequest(http.MethodPost, "/cli/start", nil)
	r.Header.Set("Authorization", "Bearer "+one)
	if _, err := s.tools.Authorize(r); err == nil {
		t.Fatal("the owner's check accepted the assistant's capability")
	}
	sibling, _ := s.assistantToken(s.alice.cookie, nil)
	s.toolOK(sibling, "open_conversation", map[string]any{"prompt": "c"})
	s.exec("UPDATE assistant_starts SET token_id=(SELECT token_id FROM assistant_starts WHERE conversation_id<>? AND conversation_id<>?) WHERE conversation_id=?", first, second, first)
	refused("another token's", one)
	s.exec("UPDATE access_tokens SET scope_revision='next' WHERE id=?", id(made["id"]))
	refused("an earlier revision's", two)
}

func TestTheTurnCapabilityEndsWithControl(t *testing.T) {
	for name, end := range map[string]func(*stack, *assistantRuntime, int64, int64){
		"revoked": func(s *stack, _ *assistantRuntime, _, token int64) {
			s.exec("DELETE FROM access_tokens WHERE id=?", token)
		},
		"expired": func(s *stack, _ *assistantRuntime, _, token int64) {
			s.exec("UPDATE access_tokens SET expires_at='2000-01-01T00:00:00.000Z' WHERE id=?", token)
		},
		"switch off": func(s *stack, _ *assistantRuntime, _, token int64) {
			s.exec("UPDATE access_tokens SET assistant=json_remove(assistant,'$.questions') WHERE id=?", token)
		},
		"concluded": func(s *stack, _ *assistantRuntime, conv, _ int64) {
			s.exec("UPDATE assistant_starts SET concluded=1 WHERE conversation_id=?", conv)
		},
		"archived": func(s *stack, _ *assistantRuntime, conv, _ int64) {
			s.exec("UPDATE conversations SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=?", conv)
		},
		"trashed": func(s *stack, _ *assistantRuntime, conv, _ int64) {
			s.exec("UPDATE conversations SET trashed_at=1 WHERE id=?", conv)
		},
		"shared": func(s *stack, _ *assistantRuntime, conv, _ int64) {
			s.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'viewer')", conv, s.bob.id)
		},
		"disabled": func(s *stack, _ *assistantRuntime, _, _ int64) {
			s.exec("UPDATE users SET disabled_at='2026-01-01' WHERE id=?", s.alice.id)
		},
		"left": func(s *stack, _ *assistantRuntime, _, _ int64) {
			s.exec("DELETE FROM memberships WHERE user_id=? AND workspace_id=?", s.alice.id, s.one)
		},
		"taken over": func(s *stack, _ *assistantRuntime, conv, _ int64) {
			if code, body := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/conversations/%d/messages", s.one, conv), map[string]any{"content": "mine now"}); code != 202 {
				s.t.Fatal(code, body)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, rt := assistantStack(t)
			raw, made := s.assistantToken(s.alice.cookie, nil)
			conv, capability := s.openAsking(raw, rt)
			s.toolOK(raw, "answer_question", answerArgs(conv, 1, "Q1"))
			end(s, rt, conv, id(made["id"]))
			if code, _ := s.turnTool(capability, "ask_question", map[string]any{"text": "Still there?"}); code != 404 {
				t.Fatalf("ask_question = %d", code)
			}
			if s.waitingQuestions() != 0 {
				t.Fatal("a question was stored")
			}
		})
	}
}

func TestAnAnswerIsRefusedOnceControlEnds(t *testing.T) {
	for name, query := range map[string]string{
		"shared":     "INSERT INTO conversation_members(conversation_id,user_id,role) SELECT ?1,id,'viewer' FROM users WHERE email='bob@example.com'",
		"archived":   "UPDATE conversations SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=?1",
		"concluded":  "UPDATE assistant_starts SET concluded=1 WHERE conversation_id=?1",
		"taken over": "UPDATE conversations SET tools_held=0 WHERE id=?1",
	} {
		t.Run(name, func(t *testing.T) {
			s, rt := assistantStack(t)
			raw, _ := s.assistantToken(s.alice.cookie, nil)
			conv, _ := s.openAsking(raw, rt)
			s.exec(query, conv)
			s.refusedAlike(raw, "read_question", map[string]any{"conversation_id": conv})
			s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "Q1"))
			if len(rt.inputs) != 1 {
				t.Fatal("an answer started a turn")
			}
		})
	}
}

func TestTheQuestionServiceChecksOnItsOwn(t *testing.T) {
	var svc *conversations.Service
	open := func(t *testing.T, asking bool) (*stack, *assistantRuntime, conversations.AssistantTurn, conversations.AssistantTurn) {
		s, rt := assistantStackWith(t, nil, func(made *conversations.Service) { svc = made })
		turn := func() conversations.AssistantTurn {
			raw, _ := s.assistantToken(s.alice.cookie, nil)
			conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"])
			if asking {
				s.ask(rt.inputs[len(rt.inputs)-1].Capability, "Which quarter?")
			}
			v, err := svc.AssistantTurn(t.Context(), conv)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		return s, rt, turn(), turn()
	}
	question := conversations.ChildQuestion{Text: "Which quarter?"}

	t.Run("a question needs control in its own transaction", func(t *testing.T) {
		for name, query := range map[string]string{
			"grant changed": "UPDATE access_tokens SET scope_revision='changed' WHERE id=(SELECT token_id FROM assistant_starts WHERE conversation_id=?1)",
			"revoked":       "UPDATE access_tokens SET expires_at='2000-01-01T00:00:00.000Z' WHERE id=(SELECT token_id FROM assistant_starts WHERE conversation_id=?1)",
			"taken over":    "UPDATE conversations SET tools_held=0 WHERE id=?1",
			"archived":      "UPDATE conversations SET archived_at='2026-01-01T00:00:00.000Z' WHERE id=?1",
			"trashed":       "UPDATE conversations SET trashed_at=1 WHERE id=?1",
			"concluded":     "UPDATE assistant_starts SET concluded=1 WHERE conversation_id=?1",
			"shared":        "INSERT INTO conversation_members(conversation_id,user_id,role) SELECT ?1,id,'viewer' FROM users WHERE email='bob@example.com'",
		} {
			t.Run(name, func(t *testing.T) {
				s, _, v, other := open(t, false)
				s.exec(query, v.Principal.Conversation)
				if err := svc.AskAssistant(t.Context(), v, question); err == nil || s.waitingQuestions() != 0 {
					t.Fatalf("asked after control ended: %v", err)
				}
				if err := svc.AskAssistant(t.Context(), other, question); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
	t.Run("a read and an answer need the grant and the token", func(t *testing.T) {
		s, rt, v, other := open(t, true)
		conv := v.Principal.Conversation
		with := func(questions, change bool) auth.AssistantClient {
			client, grant := v.Client, *v.Client.Token.Assistant
			grant.Questions, grant.Change = questions, change
			client.Token.Assistant = &grant
			stored, err := grant.Value()
			if err != nil {
				t.Fatal(err)
			}
			s.exec("UPDATE access_tokens SET assistant=? WHERE id=?", stored, client.Token.ID)
			return client
		}
		sent := len(rt.inputs)
		refused := func(name string, client auth.AssistantClient, read bool) {
			t.Helper()
			if _, err := svc.AssistantReadQuestion(t.Context(), client, conv); (err == nil) != read {
				t.Fatalf("%s read the question: %v", name, err)
			}
			if _, err := svc.AssistantAnswer(t.Context(), client, conv, 1, "Q1"); err == nil || len(rt.inputs) != sent || s.waitingQuestions() != 2 {
				t.Fatalf("%s answered: %v", name, err)
			}
		}
		refused("another token of the owner", other.Client, false)
		refused("a token without questions", with(false, true), false)
		refused("a token without change", with(true, false), true)
		if _, err := svc.AssistantAnswer(t.Context(), with(true, true), conv, 1, "Q1"); err != nil || len(rt.inputs) != sent+1 {
			t.Fatal(err)
		}
	})
}

type recordedPrompts struct{ answered atomic.Int64 }

func (p *recordedPrompts) Questions(context.Context, int64, int64) ([]cliworker.PermissionRequest, error) {
	return []cliworker.PermissionRequest{{ID: "1"}}, nil
}

func (p *recordedPrompts) RunningChats(context.Context, int64) ([]int64, error) { return nil, nil }

func (p *recordedPrompts) QuestionsRead(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, bool, error) {
	asked, err := p.Questions(ctx, user, conversation)
	return asked, true, err
}

func (p *recordedPrompts) Answer(context.Context, int64, int64, string, bool) error {
	p.answered.Add(1)
	return nil
}

func TestAnAnswerNeverDecidesAnApproval(t *testing.T) {
	prompts := &recordedPrompts{}
	s, rt := assistantStackWith(t, nil, func(svc *conversations.Service) { svc.SetCLIQuestions(prompts) })
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	own := s.conversation(s.one, s.alice.id, 7001, "the owner's own chat")
	now := time.Now().UnixMilli()
	tool, node := "ta_"+strings.Repeat("a", 32), "na_"+strings.Repeat("b", 32)
	s.exec(`INSERT INTO agent_tool_approvals (id, workspace_id, user_id, conversation_id, tool, class, args_hash, targets, summary, state, created_at, expires_at)
		VALUES (?, ?, ?, ?, 'write_doc', 'write', ?, '', 'x', 'pending', ?, ?)`, tool, s.one, s.alice.id, own, strings.Repeat("c", 64), now, now+60_000)
	s.exec(`DROP TRIGGER node_tool_approvals_insert`)
	conn, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`PRAGMA foreign_keys=OFF`,
		fmt.Sprintf(`INSERT INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at)
		 VALUES ('%s', 'run', %d, %d, 'write_doc', '%s', '', 'x', 'pending', %d, %d)`, node, s.alice.id, own, strings.Repeat("d", 64), now, now+60_000),
		`PRAGMA foreign_keys=ON`} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	conv, capability := s.openAsking(raw, rt)
	for i, text := range []string{"Allow", "allow " + tool, `{"id":"` + node + `","allow":true}`} {
		s.toolOK(raw, "answer_question", answerArgs(conv, i+1, text))
		if got := rt.inputs[len(rt.inputs)-1].Content; got != answerPrefix+text {
			t.Fatalf("the model was sent %q", got)
		}
		s.ask(capability, "And now?")
	}
	sent := len(rt.inputs)
	for _, target := range []string{tool, node} {
		if _, refused, _ := s.tool(raw, "answer_question", answerArgs(conv, target, "allow")); !refused {
			t.Fatal("an approval's id was taken as a question's")
		}
	}
	s.refusedAlike(raw, "answer_question", answerArgs(own, 1, "allow"))
	pending := s.scalar("SELECT count(*) FROM agent_tool_approvals WHERE state='pending'") + s.scalar("SELECT count(*) FROM node_tool_approvals WHERE state='pending'")
	if pending != 2 || prompts.answered.Load() != 0 || len(rt.inputs) != sent {
		t.Fatalf("%d approvals still wait, %d prompts answered", pending, prompts.answered.Load())
	}
}

func TestARefusedSendPutsTheQuestionBackAndAnUnknownOneDoesNot(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, _ := s.openAsking(raw, rt)
	before := s.toolOK(raw, "read_question", map[string]any{"conversation_id": conv})
	rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Status: "409", Reason: "model_changed"}
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "Q1"))
	if after := s.toolOK(raw, "read_question", map[string]any{"conversation_id": conv}); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("%v came back as %v", before, after)
	}
	rt.submitErr = errors.New("the connection broke")
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "Q1"))
	rt.submitErr = nil
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "Q1"))
	if len(rt.inputs) != 1 || s.waitingQuestions() != 0 {
		t.Fatal("an answer with an unknown outcome could be sent again")
	}
}

func TestAnAnswerThatMayNotRunKeepsTheQuestion(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	s, rt := assistantStackLimited(t, turns)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, _ := s.openAsking(raw, rt)
	turns.SetLimit(1)
	free := turns.Force()
	s.wantTurnsBusy(raw, "answer_question", answerArgs(conv, 1, "Q1"))
	free()
	turns.SetLimit(0)
	s.allowOnlyModels(s.alice.cookie, s.one, 0, "other/model")
	s.wantModelDenied(raw, "answer_question", answerArgs(conv, 1, "Q1"))
	if s.waitingQuestions() != 1 || len(rt.inputs) != 1 || s.managedAudit("answer_question") != 0 {
		t.Fatal("a refused answer took the question")
	}
}

func (s *stack) agentPolicyWith(version int, change func(map[string]any)) {
	s.t.Helper()
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.agentPolicyPath(s.one), agentPolicyBody(version, change)); code != 200 {
		s.t.Fatal(code, reply)
	}
}

func TestQuestionsKeepToTheAgentPolicy(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, capability := s.openAsking(raw, rt)
	denied := func(token, name string, code apierr.Code) {
		t.Helper()
		if _, refused, text := s.tool(token, name, answerArgs(conv, 1, "x")); !refused || !strings.Contains(text, string(code)) {
			t.Fatalf("%s: %v %s", name, refused, text)
		}
	}
	s.agentPolicyWith(0, func(b map[string]any) { b["approval_classes"] = []string{"external", "write"} })
	denied(raw, "answer_question", apierr.CodeAgentApprovalUnavailable)
	s.agentPolicyWith(1, func(b map[string]any) { b["denied_classes"] = []string{"external"} })
	denied(raw, "answer_question", apierr.CodeAgentToolDenied)
	s.agentPolicyWith(2, func(b map[string]any) { b["denied_classes"] = []string{"write"} })
	s.toolOK(raw, "answer_question", answerArgs(conv, 1, "Q1"))
	if in := rt.inputs[1]; in.Capability != "" || in.OfferedTools == nil || len(in.OfferedTools) != 0 {
		t.Fatalf("a denied class was offered: %+v", in)
	}
	if code, out := s.turnTool(capability, "ask_question", map[string]any{"text": "Which?"}); code != 403 || !strings.Contains(out, string(apierr.CodeAgentToolDenied)) {
		t.Fatal(code, out)
	}
}

func TestABatchWaitsForAnAnswerBeforeItsDependents(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	rt.onSubmit = func(in agentrt.Input) {
		if in.Content == "do a" {
			s.ask(in.Capability, "Which quarter?")
		}
	}
	items := batchItems("a", "b")
	items[1].(map[string]any)["depends_on"] = []any{"a"}
	out := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})
	first := out["conversations"].([]any)[0].(map[string]any)["conversation_id"]
	args := map[string]any{"conversation_ids": []any{first}, "seconds": 20}
	started := time.Now()
	got := s.toolOK(raw, "wait_conversations", args)
	if got["state"] != "needs_answer" || got["conversations"].([]any)[0].(map[string]any)["state"] != "needs_answer" || len(rt.inputs) != 1 {
		t.Fatal(got, len(rt.inputs))
	}
	if time.Since(started) > 10*time.Second {
		t.Fatal("the wait ran out its time although only an answer could move it")
	}
	args["first"] = true
	if got := s.toolOK(raw, "wait_conversations", args); got["state"] != "needs_answer" {
		t.Fatal(got)
	}
	s.toolOK(raw, "answer_question", answerArgs(first, 1, "Q1"))
	if got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{first}}); got["state"] != "done" || len(rt.inputs) != 3 || rt.inputs[2].Content != "do b" {
		t.Fatal(got, rt.inputs)
	}
}

func TestAMessageAStopAndAConclusionEndTheWaitingQuestion(t *testing.T) {
	for name, args := range map[string]map[string]any{
		"send_message":          {"prompt": "never mind"},
		"stop_conversation":     {},
		"conclude_conversation": {},
	} {
		t.Run(name, func(t *testing.T) {
			s, rt := assistantStack(t)
			raw, _ := s.assistantToken(s.alice.cookie, nil)
			conv, _ := s.openAsking(raw, rt)
			args["conversation_id"] = conv
			s.toolOK(raw, name, args)
			sent := len(rt.inputs)
			s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, "Q1"))
			if len(rt.inputs) != sent || s.waitingQuestions() != 0 {
				t.Fatal("the question still waits")
			}
		})
	}
}

func TestABatchItemThatEndsUnansweredStartsNoDependent(t *testing.T) {
	for name, end := range map[string]func(*stack, *assistantRuntime, string, map[string]any){
		"stopped": func(s *stack, _ *assistantRuntime, raw string, of map[string]any) {
			s.toolOK(raw, "stop_conversation", of)
		},
		"concluded": func(s *stack, _ *assistantRuntime, raw string, of map[string]any) {
			s.toolOK(raw, "conclude_conversation", of)
		},
		"answered with an unknown outcome": func(s *stack, rt *assistantRuntime, raw string, of map[string]any) {
			rt.submitErr = errors.New("the connection broke")
			s.refusedAlike(raw, "answer_question", answerArgs(of["conversation_id"], 1, "Q1"))
			rt.submitErr = nil
		},
		"written to with an unknown outcome": func(s *stack, rt *assistantRuntime, raw string, of map[string]any) {
			rt.submitErr = errors.New("the connection broke")
			s.refusedAlike(raw, "send_message", map[string]any{"conversation_id": of["conversation_id"], "prompt": "go on"})
			rt.submitErr = nil
		},
		"taken over": func(s *stack, _ *assistantRuntime, _ string, of map[string]any) {
			if code, body := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/conversations/%d/messages", s.one, id(of["conversation_id"])), map[string]any{"content": "Q1"}); code != 202 {
				s.t.Fatal(code, body)
			}
		},
		"deleted": func(s *stack, _ *assistantRuntime, _ string, of map[string]any) {
			s.exec("DELETE FROM conversations WHERE id=?", of["conversation_id"])
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, rt := assistantStack(t)
			raw, _ := s.assistantToken(s.alice.cookie, nil)
			rt.onSubmit = func(in agentrt.Input) {
				if in.Content == "do a" {
					s.ask(in.Capability, "Which quarter?")
				}
			}
			items := batchItems("a", "b", "c")
			items[1].(map[string]any)["depends_on"] = []any{"a"}
			opened := s.toolOK(raw, "open_conversations", map[string]any{"conversations": items})["conversations"].([]any)
			end(s, rt, raw, map[string]any{"conversation_id": opened[0].(map[string]any)["conversation_id"]})
			got := s.toolOK(raw, "wait_conversations", map[string]any{"conversation_ids": []any{opened[2].(map[string]any)["conversation_id"]}})
			if got["state"] != "done" || s.scalar("SELECT count(*) FROM assistant_batch_items WHERE item_key='b' AND state='failed'") != 1 {
				t.Fatal(got)
			}
			for _, in := range rt.inputs {
				if strings.HasPrefix(in.Content, "do b") {
					t.Fatal("a dependent started on work that never finished")
				}
			}
		})
	}
}

func TestAWaitSaysHowAQuestionEnded(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, _ := s.openAsking(raw, rt)
	one, many := map[string]any{"conversation_id": conv}, map[string]any{"conversation_ids": []any{conv}}
	want := func(state string) {
		t.Helper()
		if got := s.toolOK(raw, "wait_conversation", one); got["state"] != state {
			t.Fatalf("wait_conversation = %v, want %s", got, state)
		}
		if got := s.toolOK(raw, "wait_conversations", many); got["conversations"].([]any)[0].(map[string]any)["state"] != state {
			t.Fatalf("wait_conversations = %v, want %s", got, state)
		}
	}
	want("needs_answer")
	s.toolOK(raw, "stop_conversation", one)
	want("unanswered")
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "go on"})
	want("done")
	s.ask(rt.inputs[1].Capability, "And now?")
	want("needs_answer")

	during := make(chan string, 2)
	beside := func(name string, args map[string]any) {
		_, _, text := s.tool(raw, name, args)
		during <- text
	}
	rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Status: "409", Reason: "model_changed"}
	rt.onSubmit = func(agentrt.Input) {
		go beside("wait_conversation", one)
		go beside("wait_conversations", many)
		time.Sleep(300 * time.Millisecond)
	}
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 2, "Q1"))
	for range 2 {
		if got := <-during; !strings.Contains(got, `"needs_answer"`) {
			t.Fatalf("a wait beside an answer that was refused = %s", got)
		}
	}
	rt.submitErr, rt.onSubmit = nil, nil
	s.toolOK(raw, "answer_question", answerArgs(conv, 2, "Q1"))
	want("done")
}

func TestAStopEndsAQuestionAskedWhileItStops(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"])
	rt.onAbort = func() { s.ask(rt.inputs[0].Capability, "One more?") }
	s.toolOK(raw, "stop_conversation", map[string]any{"conversation_id": conv})
	if s.waitingQuestions() != 0 {
		t.Fatal("the question outlived the stop")
	}
}

func TestAQuestionAskedWhileItsMessageIsBeingRecordedIsKept(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv, _ := s.openAsking(raw, rt)
	rt.onSubmit = func(in agentrt.Input) {
		s.ask(in.Capability, "Quick one?")
	}
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "go on"})
	if q := s.toolOK(raw, "read_question", map[string]any{"conversation_id": conv}); id(q["question_id"]) != 2 || q["text"] != "Quick one?" {
		t.Fatal(q)
	}
}

func TestAQuestionDoesNotOutliveAStartThatFailed(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, map[string]any{"open": "ask"})
	req := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["request_id"])
	path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, req)
	rt.submitErr = errors.New("the connection broke")
	asked := false
	rt.onSubmit = func(in agentrt.Input) {
		if !asked {
			asked = true
			s.ask(in.Capability, "Which quarter?")
		}
	}
	if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": true}); code != 503 || !asked {
		t.Fatal(code, asked)
	}
	if s.waitingQuestions() != 0 {
		t.Fatal("the request kept the question of the conversation it lost")
	}
}

func TestAnswersAndQuestionsAreBounded(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, nil)
	conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"])
	capability := rt.inputs[0].Capability
	for _, args := range []map[string]any{{"text": " "}, {"text": strings.Repeat("x", 4096)}, {"text": "a", "options": strings.Split("123456789", "")}, {"text": "a", "extra": 1}} {
		if code, _ := s.turnTool(capability, "ask_question", args); code != 400 {
			t.Fatalf("%.40v = %d", args, code)
		}
	}
	s.ask(capability, "Which?")
	for range 27 {
		s.refusedAlike(raw, "answer_question", answerArgs(conv, 9, "x"))
	}
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, " "))
	s.refusedAlike(raw, "answer_question", answerArgs(conv, 1, strings.Repeat("x", 16<<10+1)))
	s.toolOK(raw, "answer_question", answerArgs(conv, 1, strings.Repeat("x", 16<<10)))
	s.ask(capability, "Which?")
	if _, refused, text := s.tool(raw, "answer_question", answerArgs(conv, 2, "x")); !refused || !strings.Contains(text, "too many calls just now") {
		t.Fatal(refused, text)
	}
	if len(rt.inputs) != 2 || s.waitingQuestions() != 1 {
		t.Fatal("an answer over the limit was sent")
	}
}
