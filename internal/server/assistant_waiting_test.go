package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

const promptMarker = "zanzibar-marker"

type workerPrompts struct {
	*cliaccounts.Service
	mu       sync.Mutex
	waiting  map[int64][]cliworker.PermissionRequest
	failing  map[int64]bool
	partial  map[int64]bool
	onAsk    func(conversation int64)
	answered int
}

func (w *workerPrompts) QuestionsRead(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.onAsk != nil {
		w.onAsk(conversation)
	}
	if w.failing[conversation] {
		return nil, false, errors.New(promptMarker + " is unreachable")
	}
	mine, whole, err := w.Service.QuestionsRead(ctx, user, conversation)
	return append(slices.Clone(w.waiting[conversation]), mine...), whole && !w.partial[conversation], err
}

func (w *workerPrompts) Answer(ctx context.Context, user, conversation int64, id string, allow bool) error {
	w.mu.Lock()
	w.answered++
	w.mu.Unlock()
	return w.Service.Answer(ctx, user, conversation, id, allow)
}

type waitingStack struct {
	*approvalStack
	worker *workerPrompts
	agent  int64
}

func newWaitingStack(t *testing.T) *waitingStack {
	t.Helper()
	w := &waitingStack{approvalStack: &approvalStack{now: time.Now()}, agent: 40_000}
	w.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		w.store = toolapproval.NewStore(sqlDB, func() time.Time { return w.now })
		accounts := cliaccounts.New(sqlDB, cliaccounts.Off, nil)
		accounts.SetToolApprovals(w.store)
		w.worker = &workerPrompts{Service: accounts, waiting: map[int64][]cliworker.PermissionRequest{}, failing: map[int64]bool{}, partial: map[int64]bool{}}
		svc := conversations.New(sqlDB, nil)
		svc.SetCLIQuestions(w.worker)
		o.Conversations = svc
		o.Tools.SetConversations(svc)
	})
	return w
}

func (w *waitingStack) private(ws, owner int64) int64 {
	w.t.Helper()
	w.agent++
	return w.conversation(ws, owner, w.agent, promptMarker+" title")
}

func (w *waitingStack) prompt(conversation int64, id string, ago time.Duration) {
	w.waiting(conversation, cliworker.PermissionRequest{
		ID: id, Turn: promptMarker, CLI: cliworker.Claude, Tool: promptMarker, Kind: cliworker.ActionKind(promptMarker),
		Input: promptMarker, Class: promptMarker, AskedAt: w.now.Add(-ago),
	})
}

func (w *waitingStack) waiting(conversation int64, q cliworker.PermissionRequest) {
	w.worker.waiting[conversation] = append(w.worker.waiting[conversation], q)
}

func (w *waitingStack) assistant(who person, grant map[string]any) string {
	w.t.Helper()
	code, made := w.browser(who.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", w.one), map[string]any{"name": "assistant", "assistant": grant})
	if code != 201 {
		w.t.Fatalf("%d %v", code, made)
	}
	return made["token"].(string)
}

func (w *waitingStack) list(raw string, args map[string]any) ([]map[string]any, bool) {
	w.t.Helper()
	_, refused, body := w.tool(raw, "list_waiting_prompts", args)
	if refused {
		w.t.Fatalf("list_waiting_prompts refused: %s", body)
	}
	if strings.Contains(body, promptMarker) {
		w.t.Fatalf("the reply holds a prompt's own text: %s", body)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		w.t.Fatalf("%v: %s", err, body)
	}
	var prompts []map[string]any
	var incomplete bool
	if err := errors.Join(json.Unmarshal(out["prompts"], &prompts), json.Unmarshal(out["incomplete"], &incomplete)); err != nil || len(out) != 2 {
		w.t.Fatalf("the reply is not the closed one: %v %s", err, body)
	}
	return prompts, incomplete
}

func listedConversations(prompts []map[string]any) []int64 {
	out := []int64{}
	for _, p := range prompts {
		out = append(out, int64(p["conversation_id"].(float64)))
	}
	return out
}

var waitingGrant = map[string]any{"open": "blocked", "waiting": true}

func TestAnAssistantListsAWaitingPromptOfEachKindWithClosedFieldsAndLeavesItPending(t *testing.T) {
	w := newWaitingStack(t)
	cli, computer, tool := w.private(w.one, w.bob.id), w.private(w.one, w.bob.id), w.private(w.one, w.bob.id)
	w.prompt(cli, "q1", 3*time.Minute)
	w.prompt(computer, toolapproval.ComputerPrefix+strings.Repeat("a", 32), 2*time.Minute)
	row := w.ask(w.one, w.bob.id, tool, promptMarker)

	raw := w.assistant(w.bob, waitingGrant)
	prompts, incomplete := w.list(raw, map[string]any{})
	if incomplete || !slices.Equal(listedConversations(prompts), []int64{cli, computer, tool}) {
		t.Fatalf("listed %v (incomplete %v), want the three oldest first", prompts, incomplete)
	}
	for i, want := range []struct {
		kind   string
		fields []string
	}{
		{"cli", []string{"asked_at", "conversation_id", "kind"}},
		{"computer", []string{"asked_at", "conversation_id", "kind"}},
		{"tool", []string{"asked_at", "class", "conversation_id", "expires_at", "kind"}},
	} {
		fields := []string{}
		for name := range prompts[i] {
			fields = append(fields, name)
		}
		slices.Sort(fields)
		if prompts[i]["kind"] != want.kind || !slices.Equal(fields, want.fields) {
			t.Errorf("prompt %d = %v, want kind %s with only %v", i, prompts[i], want.kind, want.fields)
		}
	}
	if prompts[2]["class"] != "write" {
		t.Errorf("the tool's class = %v", prompts[2]["class"])
	}
	if got := w.state(row); got != "pending" || w.worker.answered != 0 {
		t.Fatalf("after listing, the question is %s and %d answers were sent", got, w.worker.answered)
	}
}

func TestAnAssistantIsNotToldOfAPromptOutsideItsOwnersPrivateConversations(t *testing.T) {
	w := newWaitingStack(t)
	mine := w.private(w.one, w.bob.id)
	others, elsewhere, sharedWithBob := w.private(w.one, w.carol.id), w.private(w.two, w.bob.id), w.private(w.one, w.carol.id)
	sharedByBob, archived, trashed := w.private(w.one, w.bob.id), w.private(w.one, w.bob.id), w.private(w.one, w.bob.id)
	for i, conversation := range []int64{mine, others, elsewhere, sharedWithBob, sharedByBob, archived, trashed} {
		w.prompt(conversation, fmt.Sprintf("q%d", i), time.Minute)
	}
	for conversation, member := range map[int64]int64{sharedWithBob: w.bob.id, sharedByBob: w.carol.id} {
		w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conversation, member)
	}
	w.exec(`UPDATE conversations SET archived_at = 1 WHERE id = ?`, archived)
	w.exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, trashed)

	prompts, incomplete := w.list(w.assistant(w.bob, waitingGrant), map[string]any{})
	if incomplete || !slices.Equal(listedConversations(prompts), []int64{mine}) {
		t.Fatalf("listed %v (incomplete %v), want only conversation %d", prompts, incomplete, mine)
	}
}

func TestAConversationSharedWhileItsPromptsAreReadIsLeftOut(t *testing.T) {
	w := newWaitingStack(t)
	conversation := w.private(w.one, w.bob.id)
	w.prompt(conversation, "q", time.Minute)
	raw := w.assistant(w.bob, waitingGrant)
	w.worker.onAsk = func(id int64) {
		w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, id, w.carol.id)
	}
	if prompts, _ := w.list(raw, map[string]any{}); len(prompts) != 0 {
		t.Fatalf("listed %v of a conversation shared meanwhile", prompts)
	}
}

func TestTheWaitingListSaysWhenItIsNotTheWholeAnswer(t *testing.T) {
	w := newWaitingStack(t)
	first, second := w.private(w.one, w.bob.id), w.private(w.one, w.bob.id)
	w.prompt(first, "q1", 2*time.Minute)
	w.prompt(second, "q2", time.Minute)
	raw := w.assistant(w.bob, waitingGrant)
	if prompts, incomplete := w.list(raw, map[string]any{"limit": 1}); !incomplete || !slices.Equal(listedConversations(prompts), []int64{first}) {
		t.Fatalf("a limit of 1 = %v (incomplete %v)", prompts, incomplete)
	}
	w.worker.failing[first] = true
	if prompts, incomplete := w.list(raw, map[string]any{}); !incomplete || !slices.Equal(listedConversations(prompts), []int64{second}) {
		t.Fatalf("with one conversation unreadable = %v (incomplete %v)", prompts, incomplete)
	}
	w.worker.failing[first] = false
	w.worker.partial[first] = true
	if prompts, incomplete := w.list(raw, map[string]any{}); !incomplete || len(prompts) != 2 {
		t.Fatalf("with one conversation read in part = %v (incomplete %v)", prompts, incomplete)
	}
	w.worker.partial[first] = false
	if prompts, incomplete := w.list(raw, map[string]any{}); incomplete || len(prompts) != 2 {
		t.Fatalf("with everything read = %v (incomplete %v)", prompts, incomplete)
	}
	for range 98 {
		w.private(w.one, w.bob.id)
	}
	created := false
	w.worker.onAsk = func(int64) {
		if !created {
			created = true
			w.exec(`UPDATE conversations SET updated_at = '9999-01-01T00:00:00.000Z' WHERE id = ?`, w.private(w.one, w.bob.id))
		}
	}
	if prompts, incomplete := w.list(raw, map[string]any{}); !incomplete {
		t.Fatalf("a conversation made meanwhile pushed one out, and the list %v says it is whole", prompts)
	}
	w.worker.onAsk = nil
	for range 2 {
		w.private(w.one, w.bob.id)
	}
	if _, incomplete := w.list(raw, map[string]any{}); !incomplete {
		t.Fatal("more conversations than one call reads, and the list says it is whole")
	}
	for _, limit := range []int{0, 21, -1} {
		if _, refused, body := w.tool(raw, "list_waiting_prompts", map[string]any{"limit": limit}); !refused {
			t.Fatalf("limit %d = %s", limit, body)
		}
	}
}

func TestAPromptWithAnImpossibleTimeDoesNotBreakTheList(t *testing.T) {
	w := newWaitingStack(t)
	conversation := w.private(w.one, w.bob.id)
	w.waiting(conversation, cliworker.PermissionRequest{ID: "future", AskedAt: time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -23*60*60))})
	w.waiting(conversation, cliworker.PermissionRequest{ID: "past"})
	prompts, _ := w.list(w.assistant(w.bob, waitingGrant), map[string]any{})
	if len(prompts) != 2 {
		t.Fatalf("listed %v", prompts)
	}
	for _, p := range prompts {
		asked, err := time.Parse(time.RFC3339, p["asked_at"].(string))
		if err != nil || time.Since(asked) < -time.Minute || time.Since(asked) > 25*time.Hour {
			t.Errorf("asked_at = %v (%v)", p["asked_at"], err)
		}
	}
}

func TestOnlyTheWaitingSwitchGivesListWaitingPromptsAndItIsLimited(t *testing.T) {
	w := newWaitingStack(t)
	conversation := w.private(w.one, w.bob.id)
	w.prompt(conversation, "q", time.Minute)
	others := w.assistant(w.bob, map[string]any{"open": "ask", "change": true, "files": true, "routines": true, "shared": true, "skills": true, "questions": true, "turn_files": true, "attach": true, "cli": "ask", "cli_accounts": true, "waiting": false})
	checkAssistantTools(t, w.assistantSession(others), map[string]bool{"list_waiting_prompts": false, "list_skills": true})
	general, _ := w.newToken(w.bob.cookie, w.one, "client")
	checkAssistantTools(t, w.assistantSession(general), map[string]bool{"list_waiting_prompts": false})
	if n := w.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.waiting') IS NOT NULL`); n != 0 {
		t.Fatalf("the switch is stored %d times while off", n)
	}

	raw := w.assistant(w.bob, waitingGrant)
	checkAssistantTools(t, w.assistantSession(raw), map[string]bool{"list_waiting_prompts": true, "read_doc": false, "list_skills": false, "open_conversation": false, "read_conversation": false})
	if n := w.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_created' AND json_extract(details,'$.waiting')=1`); n != 1 {
		t.Fatalf("the switch turned on is audited %d times", n)
	}
	for range 12 {
		w.list(raw, map[string]any{})
	}
	if _, refused, body := w.tool(raw, "list_waiting_prompts", map[string]any{}); !refused || !strings.Contains(body, "try again in ") {
		t.Fatalf("a call past the limit = %v %s", refused, body)
	}
	w.list(w.assistant(w.bob, waitingGrant), map[string]any{})
}
