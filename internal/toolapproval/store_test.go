package toolapproval_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/toolapproval"
	"taskto.ai/taskto/internal/toolapproval/toolapprovaltest"
)

type world struct {
	t     *testing.T
	db    *sql.DB
	now   time.Time
	store *toolapproval.Store
	next  int64
}

type seat struct {
	workspace, user, conversation int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: sqlDB, now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC), next: 100}
	w.store = toolapproval.NewStore(sqlDB, func() time.Time { return w.now })
	w.exec(`INSERT INTO workspaces (id, name) VALUES (1, 'One'), (2, 'Two')`)
	return w
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(query, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) count(query string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.db.QueryRow(query, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) person(workspace int64) int64 {
	w.t.Helper()
	w.next++
	id := w.next
	w.exec(`INSERT INTO users (id, email, name, password_hash) VALUES (?, ?, 'Person', 'x')`, id, fmt.Sprintf("u%d@example.test", id))
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, workspace, id)
	return id
}

func (w *world) conversationOf(workspace, user int64) int64 {
	w.t.Helper()
	w.next++
	w.exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id) VALUES (?, ?, ?, ?)`, w.next, workspace, user, w.next+1000)
	return w.next
}

func (w *world) seat() seat {
	w.t.Helper()
	user := w.person(1)
	return seat{workspace: 1, user: user, conversation: w.conversationOf(1, user)}
}

func (w *world) space() int64 {
	w.t.Helper()
	w.next++
	w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, 1, 'shared', 'Team')`, w.next)
	return w.next
}

func (s seat) call(tool string, args string) toolapproval.Call {
	return toolapproval.Call{Workspace: s.workspace, User: s.user, Conversation: s.conversation, Tool: tool, Class: "write", Args: json.RawMessage(args)}
}

func (w *world) ask(c toolapproval.Call) toolapproval.Question {
	w.t.Helper()
	q, err := w.store.Ask(context.Background(), c)
	if err != nil {
		w.t.Fatalf("ask: %v", err)
	}
	return q
}

func (w *world) allowed(s seat, c toolapproval.Call) string {
	w.t.Helper()
	q := w.ask(c)
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, q.ID, true); err != nil {
		w.t.Fatal(err)
	}
	return q.ID
}

func (w *world) state(id string) string {
	var state string
	if err := w.db.QueryRow(`SELECT state FROM agent_tool_approvals WHERE id = ?`, id).Scan(&state); err != nil {
		return "none"
	}
	return state
}

func TestTheHashOfAFixedCallIsPinned(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"write_doc", `{"a":1,"b":{"c":2}}`, "a2c6af536e058a9c1919274077dc24fdf76815c562c5a827ea58e856c9e08de2"},
		{"write_doc", `{"content":"x","path":"a.md","space_id":3}`, "c35e64b4ab1199ed6c57e4143105c1ed5d496c942b222b4f8d428e75c0734562"},
		{"delete_doc", `{}`, "ebb47e9793c3ba2995759deb0b5b7e6eb6c182c50fc7da1f03ee1ab4361c6753"},
	} {
		if got := toolapproval.Hash(tc.name, []byte(tc.args)); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestKeyOrderAndWhitespaceNeverChangeACallsHash(t *testing.T) {
	a, err := toolapproval.CallHash("write_doc", json.RawMessage(`{"space_id":3,"path":"a.md","content":"<x>"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := toolapproval.CallHash("write_doc", json.RawMessage("{ \"content\": \"<x>\",\n \"path\": \"a.md\", \"space_id\": 3 }"))
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("the same call hashed differently")
	}
	for name, other := range map[string]string{
		"another value": `{"space_id":4,"path":"a.md","content":"<x>"}`,
		"a new field":   `{"space_id":3,"path":"a.md","content":"<x>","message":"m"}`,
	} {
		if c, _ := toolapproval.CallHash("write_doc", json.RawMessage(other)); c == a {
			t.Errorf("%s hashed the same", name)
		}
	}
	if c, _ := toolapproval.CallHash("move_doc", json.RawMessage(`{"space_id":3,"path":"a.md","content":"<x>"}`)); c == a {
		t.Error("another tool hashed the same")
	}
}

func TestAnIdenticalLiveCallGetsTheSameRow(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	first := w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`))
	again := w.ask(s.call("write_doc", "{\"content\": \"x\", \"path\": \"a.md\", \"space_id\": 1}"))
	if first.ID != again.ID || first.State != toolapproval.Pending || !toolapproval.IsID(first.ID) {
		t.Fatalf("%+v then %+v", first, again)
	}
	if n := w.count(`SELECT count(*) FROM agent_tool_approvals`); n != 1 {
		t.Fatalf("%d rows", n)
	}
	other := w.ask(s.call("write_doc", `{"space_id":1,"path":"b.md","content":"x"}`))
	if other.ID == first.ID {
		t.Fatal("another call got the same row")
	}
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, first.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)); got.ID != first.ID || got.State != toolapproval.Allowed {
		t.Fatalf("an allowed call: %+v", got)
	}
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, first.ID, true); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("an answered question was answered again: %v", err)
	}
}

func TestAnAllowRunsExactlyOneCallEvenWhenRaced(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	call := s.call("write_doc", `{"space_id":1,"path":"raced.md","content":"x"}`)
	id := w.allowed(s, call)
	var wg sync.WaitGroup
	start := make(chan struct{})
	var mu sync.Mutex
	won, lost := 0, 0
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := w.store.Claim(context.Background(), call)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				won++
			case errors.Is(err, toolapproval.ErrNotValid):
				lost++
			default:
				t.Errorf("claim: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if won != 1 || lost != 11 || w.state(id) != "used" {
		t.Fatalf("%d won, %d lost, the row is %q", won, lost, w.state(id))
	}
	if err := w.store.Claim(context.Background(), call); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a used approval was claimed again: %v", err)
	}
	if again := w.ask(call); again.ID == id || again.State != toolapproval.Pending {
		t.Fatalf("the call after its use: %+v", again)
	}
}

func TestAnApprovalIsClaimedOnlyForTheCallItWasGivenFor(t *testing.T) {
	w := newWorld(t)
	space := w.space()
	args := fmt.Sprintf(`{"space_id":%d,"path":"exact.md","content":"x"}`, space)
	s := w.seat()
	call := s.call("write_doc", args)
	w.allowed(s, call)

	other := w.seat()
	elsewhere := w.person(2)
	for name, violated := range map[string]toolapproval.Call{
		"another tool":         s.call("move_doc", args),
		"other arguments":      s.call("write_doc", fmt.Sprintf(`{"space_id":%d,"path":"exact.md","content":"y"}`, space)),
		"another target":       s.call("write_doc", `{"space_id":999,"path":"exact.md","content":"x"}`),
		"another conversation": {Workspace: s.workspace, User: s.user, Conversation: other.conversation, Tool: "write_doc", Class: "write", Args: json.RawMessage(args)},
		"another user":         {Workspace: s.workspace, User: other.user, Conversation: s.conversation, Tool: "write_doc", Class: "write", Args: json.RawMessage(args)},
		"another workspace":    {Workspace: 2, User: elsewhere, Conversation: s.conversation, Tool: "write_doc", Class: "write", Args: json.RawMessage(args)},
	} {
		if err := w.store.Claim(context.Background(), violated); !errors.Is(err, toolapproval.ErrNotValid) {
			t.Errorf("%s: the claim was not refused: %v", name, err)
		}
	}
	if n := w.count(`SELECT count(*) FROM agent_tool_approvals WHERE state = 'allowed'`); n != 1 {
		t.Fatalf("%d allowed rows left", n)
	}

	w.exec(`DELETE FROM spaces WHERE id = ?`, space)
	w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, 1, 'shared', 'Again')`, space)
	if err := w.store.Claim(context.Background(), call); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a space made again with the same id: %v", err)
	}

	againSpace := w.space()
	againArgs := fmt.Sprintf(`{"space_id":%d,"path":"again.md","base_version":"v"}`, againSpace)
	t2 := w.seat()
	del := t2.call("delete_doc", againArgs)
	w.allowed(t2, del)
	w.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT id, generation, 'again.md' FROM spaces WHERE id = ?`, againSpace)
	if err := w.store.Claim(context.Background(), del); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a document made again at the same path: %v", err)
	}

	for _, state := range []string{"pending", "denied"} {
		t3 := w.seat()
		c := t3.call("write_doc", `{"space_id":1,"path":"`+state+`.md","content":"x"}`)
		q := w.ask(c)
		if state == "denied" {
			if err := w.store.Answer(context.Background(), t3.workspace, t3.user, t3.conversation, q.ID, false); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.store.Claim(context.Background(), c); !errors.Is(err, toolapproval.ErrNotValid) {
			t.Errorf("a %s question was claimed: %v", state, err)
		}
	}
}

func TestAnExpiredApprovalRunsNothing(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	call := s.call("write_doc", `{"space_id":1,"path":"late.md","content":"x"}`)
	id := w.allowed(s, call)
	pending := w.ask(s.call("write_doc", `{"space_id":1,"path":"never.md","content":"x"}`))

	w.now = w.now.Add(toolapproval.Life - time.Millisecond)
	if err := w.store.Claim(context.Background(), call); err != nil {
		t.Fatalf("a claim just before the end: %v", err)
	}
	if w.state(id) != "used" {
		t.Fatalf("%q", w.state(id))
	}

	second := s.call("write_doc", `{"space_id":1,"path":"second.md","content":"x"}`)
	w.now = w.now.Add(-toolapproval.Life + time.Millisecond)
	secondID := w.allowed(s, second)
	w.now = w.now.Add(toolapproval.Life)
	if err := w.store.Claim(context.Background(), second); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("an expired approval was claimed: %v", err)
	}
	if w.state(secondID) != "allowed" {
		t.Fatalf("a claim swept the row: %q", w.state(secondID))
	}
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, pending.ID, true); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("an expired question was answered: %v", err)
	}
	if state, err := w.store.State(context.Background(), s.workspace, s.user, s.conversation, secondID); err != nil || state != toolapproval.Expired {
		t.Fatalf("state = %q, %v", state, err)
	}
	if n, err := w.store.Expire(context.Background(), s.conversation); err != nil || n != 2 {
		t.Fatalf("expired %d rows, %v", n, err)
	}
	if got := w.ask(second); got.ID == secondID || got.State != toolapproval.Pending {
		t.Fatalf("the call after its approval expired: %+v", got)
	}
}

func TestAnApprovalOfAnEndedConversationRunsNothing(t *testing.T) {
	cases := []struct {
		name  string
		end   func(w *world, s seat)
		ended bool
	}{
		{"archived", func(w *world, s seat) {
			w.exec(`UPDATE conversations SET archived_at = '2026-12-19T00:00:00Z' WHERE id = ?`, s.conversation)
		}, true},
		{"trashed", func(w *world, s seat) { w.exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, s.conversation) }, true},
		{"held", func(w *world, s seat) { w.exec(`UPDATE conversations SET tools_held = 1 WHERE id = ?`, s.conversation) }, true},
		{"shared with a participant", func(w *world, s seat) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, s.conversation, w.person(1))
		}, true},
		{"a viewer made a participant", func(w *world, s seat) {
			reader := w.person(1)
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, s.conversation, reader)
			w.exec(`UPDATE conversation_members SET role = 'participant' WHERE conversation_id = ? AND user_id = ?`, s.conversation, reader)
		}, true},
		{"shared with a viewer", func(w *world, s seat) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, s.conversation, w.person(1))
		}, false},
		{"owner disabled", func(w *world, s seat) {
			w.exec(`UPDATE users SET disabled_at = '2026-12-19T00:00:00Z' WHERE id = ?`, s.user)
		}, true},
		{"owner left the workspace", func(w *world, s seat) {
			w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.workspace, s.user)
		}, true},
		{"deleted", func(w *world, s seat) { w.exec(`DELETE FROM conversations WHERE id = ?`, s.conversation) }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			s := w.seat()
			call := s.call("write_doc", `{"space_id":1,"path":"ended.md","content":"x"}`)
			w.allowed(s, call)
			w.ask(s.call("write_doc", `{"space_id":1,"path":"pending.md","content":"x"}`))
			tc.end(w, s)

			rows := w.count(`SELECT count(*) FROM agent_tool_approvals WHERE conversation_id = ?`, s.conversation)
			if tc.ended && rows != 0 {
				t.Fatalf("%d rows of an ended conversation are left", rows)
			}
			if !tc.ended && rows != 2 {
				t.Fatalf("%d rows, want 2", rows)
			}
			err := w.store.Claim(context.Background(), call)
			if tc.ended && !errors.Is(err, toolapproval.ErrNotValid) {
				t.Fatalf("a claim on an ended conversation: %v", err)
			}
			if !tc.ended && err != nil {
				t.Fatalf("a claim that should work: %v", err)
			}
			_, askErr := w.store.Ask(context.Background(), s.call("write_doc", `{"space_id":1,"path":"after.md","content":"x"}`))
			_, principalErr := conversations.PrincipalOf(context.Background(), w.db, s.conversation)
			if (principalErr != nil) != tc.ended || (askErr != nil) != tc.ended {
				t.Fatalf("ask: %v, principal: %v, ended: %v", askErr, principalErr, tc.ended)
			}
			if tc.ended && !errors.Is(askErr, toolapproval.ErrInactive) {
				t.Fatalf("ask on an ended conversation: %v", askErr)
			}
		})
	}
}

func TestApprovalCapsHold(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	one := func(s seat, name string) (toolapproval.Question, error) {
		return w.store.Ask(ctx, s.call("write_doc", fmt.Sprintf(`{"space_id":1,"path":%q,"content":"x"}`, name)))
	}

	t.Run("pending per conversation", func(t *testing.T) {
		s := w.seat()
		var first toolapproval.Question
		for i := range toolapproval.MaxPendingPerChat {
			q, err := one(s, fmt.Sprintf("c%d.md", i))
			if err != nil {
				t.Fatalf("question %d: %v", i, err)
			}
			if i == 0 {
				first = q
			}
		}
		if _, err := one(s, "over.md"); !errors.Is(err, toolapproval.ErrBusy) {
			t.Fatalf("a ninth question: %v", err)
		}
		if again, err := one(s, "c0.md"); err != nil || again.ID != first.ID {
			t.Fatalf("an identical call at the cap: %+v, %v", again, err)
		}
		if err := w.store.Answer(ctx, s.workspace, s.user, s.conversation, first.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := one(s, "over.md"); err != nil {
			t.Fatalf("after an answer made room: %v", err)
		}
	})

	t.Run("pending per person", func(t *testing.T) {
		user := w.person(1)
		for range toolapproval.MaxPendingPerUser / toolapproval.MaxPendingPerChat {
			s := seat{workspace: 1, user: user, conversation: w.conversationOf(1, user)}
			for i := range toolapproval.MaxPendingPerChat {
				if _, err := one(s, fmt.Sprintf("u%d.md", i)); err != nil {
					t.Fatal(err)
				}
			}
		}
		fresh := seat{workspace: 1, user: user, conversation: w.conversationOf(1, user)}
		if _, err := one(fresh, "u.md"); !errors.Is(err, toolapproval.ErrBusy) {
			t.Fatalf("a question past the person's cap: %v", err)
		}
		if _, err := one(w.seat(), "u.md"); err != nil {
			t.Fatalf("another person was held back: %v", err)
		}
	})

	t.Run("rows per conversation", func(t *testing.T) {
		s := w.seat()
		for i := range toolapproval.MaxRowsPerChat {
			q, err := one(s, fmt.Sprintf("r%d.md", i))
			if err != nil {
				t.Fatalf("row %d: %v", i, err)
			}
			if err := w.store.Answer(ctx, s.workspace, s.user, s.conversation, q.ID, false); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := one(s, "over.md"); !errors.Is(err, toolapproval.ErrBusy) {
			t.Fatalf("a row past the run's cap: %v", err)
		}
		w.now = w.now.Add(toolapproval.Life + toolapproval.Keep + time.Minute)
		if _, err := one(s, "over.md"); err != nil {
			t.Fatalf("after the old rows were pruned: %v", err)
		}
	})
}

func TestAnAskedClassIsOneAnAdminCanMakeMandatory(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	for _, class := range []string{"read", "", "other"} {
		c := s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)
		c.Class = class
		if _, err := w.store.Ask(context.Background(), c); !errors.Is(err, toolapproval.ErrClass) {
			t.Errorf("class %q: %v", class, err)
		}
	}
	for _, args := range []string{`[1]`, `"x"`, `null`, `{`} {
		if _, err := w.store.Ask(context.Background(), s.call("write_doc", args)); !errors.Is(err, toolapproval.ErrShape) {
			t.Errorf("arguments %s: %v", args, err)
		}
	}
	if n := w.count(`SELECT count(*) FROM agent_tool_approvals`); n != 0 {
		t.Fatalf("%d rows of refused questions", n)
	}
}

func TestTheSummaryShowsEveryTargetWholeOrAsksNothing(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	for _, tc := range toolapprovaltest.WholeCases() {
		raw, _ := json.Marshal(tc.Args)
		q, err := w.store.Ask(context.Background(), s.call("write_doc", string(raw)))
		if tc.Shown {
			if err != nil || q.Summary == "" || len(q.Summary) > toolapproval.SummaryBudget {
				t.Errorf("%s: %q, %v", tc.Name, q.Summary, err)
			}
			if stored := w.count(`SELECT count(*) FROM agent_tool_approvals WHERE id = ? AND summary = ?`, q.ID, q.Summary); stored != 1 {
				t.Errorf("%s: the summary is not what the row holds", tc.Name)
			}
			continue
		}
		if !errors.Is(err, toolapproval.ErrShape) {
			t.Errorf("%s: the question was made: %q, %v", tc.Name, q.Summary, err)
		}
	}
	for _, key := range []string{"space_id", "path"} {
		object := map[string]json.RawMessage{}
		for i := 0; i <= toolapproval.MaxShownKeys; i++ {
			object[fmt.Sprintf("k%02d", i)] = json.RawMessage(`1`)
		}
		object[key] = json.RawMessage(`"v"`)
		if _, ok := toolapproval.Summary(object, strings.Repeat("a", 64)); ok {
			t.Fatal("a call with more keys than can be shown made a question")
		}
	}
}

func TestOnlyTheOwnerAnswersAnApproval(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.seat()
	call := s.call("write_doc", `{"space_id":1,"path":"mine.md","content":"x"}`)
	q := w.ask(call)

	member := w.person(1)
	outsider := w.person(2)
	foreign := seat{workspace: 2, user: outsider, conversation: w.conversationOf(2, outsider)}
	for name, who := range map[string]seat{
		"another member":                    {1, member, s.conversation},
		"another member in their own":       {1, member, w.conversationOf(1, member)},
		"a user of another workspace":       {2, outsider, s.conversation},
		"the owner in another workspace":    {2, s.user, s.conversation},
		"the owner in another conversation": {1, s.user, w.conversationOf(1, s.user)},
		"another workspace's own":           foreign,
	} {
		for _, allow := range []bool{true, false} {
			if err := w.store.Answer(ctx, who.workspace, who.user, who.conversation, q.ID, allow); !errors.Is(err, toolapproval.ErrNotFound) {
				t.Errorf("%s (allow %v): %v", name, allow, err)
			}
		}
		if _, err := w.store.State(ctx, who.workspace, who.user, who.conversation, q.ID); !errors.Is(err, toolapproval.ErrNotFound) {
			t.Errorf("%s read the row's state: %v", name, err)
		}
	}
	if w.state(q.ID) != "pending" {
		t.Fatalf("the row changed to %q", w.state(q.ID))
	}
	if err := w.store.Claim(ctx, call); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a pending row was claimed: %v", err)
	}
	if err := w.store.Answer(ctx, s.workspace, s.user, s.conversation, "ta_"+strings.Repeat("0", 32), true); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("an unknown id: %v", err)
	}

	inB := foreign.call("write_doc", `{"space_id":1,"path":"mine.md","content":"x"}`)
	other := w.ask(inB)
	if other.ID == q.ID {
		t.Fatal("a row of workspace one was handed to workspace two")
	}
	if n := w.count(`SELECT count(*) FROM agent_tool_approvals WHERE workspace_id = 2`); n != 1 {
		t.Fatalf("%d rows in workspace two", n)
	}
	if err := w.store.Answer(ctx, s.workspace, s.user, s.conversation, q.ID, true); err != nil {
		t.Fatalf("the owner: %v", err)
	}
}

func TestAnApprovalsStateOnlyMovesForward(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	id := w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)).ID
	for _, step := range []struct {
		to string
		ok bool
	}{{"used", false}, {"allowed", true}, {"pending", false}, {"used", true}, {"allowed", false}, {"expired", false}} {
		_, err := w.db.Exec(`UPDATE agent_tool_approvals SET state = ?, answered_at = CASE WHEN ? = 'allowed' THEN created_at ELSE answered_at END WHERE id = ?`, step.to, step.to, id)
		if (err == nil) != step.ok {
			t.Fatalf("to %s: %v", step.to, err)
		}
	}
	for _, change := range []string{
		`UPDATE agent_tool_approvals SET tool = 'x' WHERE id = ?`,
		`UPDATE agent_tool_approvals SET args_hash = '` + strings.Repeat("a", 64) + `' WHERE id = ?`,
		`UPDATE agent_tool_approvals SET summary = '' WHERE id = ?`,
		`UPDATE agent_tool_approvals SET expires_at = expires_at + 1 WHERE id = ?`,
		`UPDATE agent_tool_approvals SET user_id = user_id + 1 WHERE id = ?`,
	} {
		if _, err := w.db.Exec(change, id); err == nil {
			t.Errorf("%s was allowed", change)
		}
	}
	if _, err := w.db.Exec(`INSERT INTO agent_tool_approvals (id, workspace_id, user_id, conversation_id, tool, class, args_hash, targets, summary, state, created_at, expires_at)
		VALUES (?, ?, ?, ?, 'write_doc', 'write', ?, '', '', 'allowed', 1, 2)`, "ta_"+strings.Repeat("1", 32), s.workspace, s.user, s.conversation, strings.Repeat("b", 64)); err == nil {
		t.Fatal("a row was written already allowed")
	}
}

func TestADeniedCallIsHeldForAShortWhileAndOnlyThatCall(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	other := w.seat()
	call := s.call("write_doc", `{"space_id":1,"path":"no.md","content":"x"}`)
	id := w.ask(call).ID
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, id, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []toolapproval.Call{call, s.call("write_doc", `{"content":"x","path":"no.md","space_id":1}`)} {
		if _, err := w.store.Ask(context.Background(), c); !errors.Is(err, toolapproval.ErrRefused) {
			t.Fatalf("a call the owner just denied: %v", err)
		}
	}
	if n := w.count(`SELECT count(*) FROM agent_tool_approvals WHERE conversation_id = ?`, s.conversation); n != 1 {
		t.Fatalf("%d rows of a held call", n)
	}
	if q, err := w.store.Ask(context.Background(), s.call("write_doc", `{"space_id":1,"path":"other.md","content":"x"}`)); err != nil || !q.New {
		t.Fatalf("another call of the same conversation: %+v, %v", q, err)
	}
	if q, err := w.store.Ask(context.Background(), toolapproval.Call{Workspace: other.workspace, User: other.user, Conversation: other.conversation, Tool: call.Tool, Class: call.Class, Args: call.Args}); err != nil || !q.New {
		t.Fatalf("the same call in another conversation: %+v, %v", q, err)
	}
	w.now = w.now.Add(toolapproval.DenyHold - time.Millisecond)
	if _, err := w.store.Ask(context.Background(), call); !errors.Is(err, toolapproval.ErrRefused) {
		t.Fatalf("a call just before the hold ends: %v", err)
	}
	w.now = w.now.Add(2 * time.Millisecond)
	if q, err := w.store.Ask(context.Background(), call); err != nil || !q.New || q.ID == id {
		t.Fatalf("a call after the hold: %+v, %v", q, err)
	}
}

func TestKeysThatDifferOnlyInCaseAreNotOneCall(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	for _, args := range []string{
		`{"space_id":1,"SPACE_ID":2,"path":"a.md"}`,
		`{"Space_Id":1,"space_id":2}`,
		`{"board":{"space_id":1,"Space_ID":2},"title":"x"}`,
		`{"BOARD":{"space_id":1,"SPACE_ID":2}}`,
	} {
		if _, ok := toolapproval.ArgumentObject(json.RawMessage(args)); ok {
			t.Errorf("%s was taken for an object", args)
		}
		for range 20 {
			if _, err := toolapproval.Targets(context.Background(), w.db, json.RawMessage(args)); !errors.Is(err, toolapproval.ErrShape) {
				t.Fatalf("targets of %s: %v", args, err)
			}
		}
		if _, err := w.store.Ask(context.Background(), s.call("write_doc", args)); !errors.Is(err, toolapproval.ErrShape) {
			t.Errorf("ask %s: %v", args, err)
		}
		if _, err := w.store.Use(context.Background(), s.call("write_doc", args)); !errors.Is(err, toolapproval.ErrNotValid) {
			t.Errorf("use %s: %v", args, err)
		}
		if n := w.count(`SELECT count(*) FROM agent_tool_approvals`); n != 0 {
			t.Errorf("%s made %d rows", args, n)
		}
	}
	if _, ok := toolapproval.ArgumentObject(json.RawMessage(`{"space_id":1,"path":"a.md","Path2":"b"}`)); !ok {
		t.Error("distinct keys were refused")
	}
}

func TestAnAnswerAlwaysCarriesItsTimeWithinTheQuestionsLife(t *testing.T) {
	for name, set := range map[string]string{
		"allowed without a time":     `UPDATE agent_tool_approvals SET state = 'allowed' WHERE id = ?`,
		"denied without a time":      `UPDATE agent_tool_approvals SET state = 'denied' WHERE id = ?`,
		"a time before the question": `UPDATE agent_tool_approvals SET state = 'denied', answered_at = created_at - 1 WHERE id = ?`,
		"a time after the question":  `UPDATE agent_tool_approvals SET state = 'allowed', answered_at = expires_at + 1 WHERE id = ?`,
		"expired with a time":        `UPDATE agent_tool_approvals SET state = 'expired', answered_at = created_at WHERE id = ?`,
		"a hold's mark on a pending": `UPDATE agent_tool_approvals SET held_at = created_at WHERE id = ?`,
		"a time on a still pending":  `UPDATE agent_tool_approvals SET answered_at = created_at WHERE id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.seat()
			id := w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)).ID
			if _, err := w.db.Exec(set, id); err == nil {
				t.Fatal("the row was changed")
			}
			if w.state(id) != "pending" {
				t.Fatalf("the row is %s", w.state(id))
			}
		})
	}
	t.Run("a time on a new question", func(t *testing.T) {
		w := newWorld(t)
		s := w.seat()
		if _, err := w.db.Exec(`INSERT INTO agent_tool_approvals (id, workspace_id, user_id, conversation_id, tool, class, args_hash, targets, summary, state, created_at, expires_at, answered_at)
			VALUES (?, ?, ?, ?, 'write_doc', 'write', ?, '', '', 'pending', 1, 2, 1)`, "ta_"+strings.Repeat("2", 32), s.workspace, s.user, s.conversation, strings.Repeat("c", 64)); err == nil {
			t.Fatal("a question was written with its answer")
		}
	})
	t.Run("the time of an answer inside the life", func(t *testing.T) {
		w := newWorld(t)
		s := w.seat()
		id := w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)).ID
		if _, err := w.db.Exec(`UPDATE agent_tool_approvals SET state = 'denied', answered_at = expires_at WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	})
}

func TestTheHoldsMarkIsSetOnceOnADeniedRow(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	call := s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)
	id := w.ask(call).ID
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, id, false); err != nil {
		t.Fatal(err)
	}
	var refused *toolapproval.RefusedError
	if _, err := w.store.Ask(context.Background(), call); !errors.As(err, &refused) || !refused.First {
		t.Fatalf("the first refusal: %v", err)
	}
	if want := w.now.Add(toolapproval.DenyHold); !refused.Until.Equal(want) {
		t.Fatalf("the hold ends %v, want %v", refused.Until, want)
	}
	w.now = w.now.Add(time.Minute)
	if _, err := w.store.Ask(context.Background(), call); !errors.As(err, &refused) || refused.First {
		t.Fatalf("the second refusal: %v", err)
	}
	if want := w.now.Add(-time.Minute).Add(toolapproval.DenyHold); !refused.Until.Equal(want) {
		t.Fatalf("a repeat moved the end of the hold to %v, want %v", refused.Until, want)
	}
	if _, err := w.db.Exec(`UPDATE agent_tool_approvals SET held_at = held_at + 1 WHERE id = ?`, id); err == nil {
		t.Fatal("the mark was changed")
	}
}

func TestTheTimeOfAnAnswerIsSetOnceWithTheAnswer(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	id := w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`)).ID
	if _, err := w.db.Exec(`UPDATE agent_tool_approvals SET answered_at = 1 WHERE id = ?`, id); err == nil {
		t.Fatal("the time of an answer was set without an answer")
	}
	if err := w.store.Answer(context.Background(), s.workspace, s.user, s.conversation, id, true); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT count(*) FROM agent_tool_approvals WHERE id = ? AND answered_at = ?`, id, w.now.UnixMilli()); n != 1 {
		t.Fatal("the answer left no time")
	}
	if _, err := w.db.Exec(`UPDATE agent_tool_approvals SET answered_at = answered_at + 1 WHERE id = ?`, id); err == nil {
		t.Fatal("the time of an answer was changed")
	}
}

func TestAClaimNamesItsRowAndHoldsWhileTheCallRuns(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	space := w.space()
	call := s.call("write_doc", fmt.Sprintf(`{"space_id":%d,"path":"a.md","content":"x"}`, space))
	want := w.allowed(s, call)
	id, err := w.store.Use(context.Background(), call)
	if err != nil || id != want {
		t.Fatalf("claimed %q, %v, want %q", id, err, want)
	}
	if _, err := w.store.Use(context.Background(), call); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a second claim: %v", err)
	}
	if err := w.store.Holds(context.Background(), id, call, true); err != nil {
		t.Fatalf("the claim before the call: %v", err)
	}
	w.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT id, generation, 'a.md' FROM spaces WHERE id = ?`, space)
	if err := w.store.Holds(context.Background(), id, call, true); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a claim whose target changed before the call: %v", err)
	}
	if err := w.store.Holds(context.Background(), id, call, false); err != nil {
		t.Fatalf("a claim after the call: %v", err)
	}
	other := s.call("write_doc", fmt.Sprintf(`{"space_id":%d,"path":"b.md","content":"x"}`, space))
	if err := w.store.Holds(context.Background(), id, other, false); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a claim held for another call: %v", err)
	}
	w.exec(`UPDATE conversations SET archived_at = '2026-12-19T00:00:00Z' WHERE id = ?`, s.conversation)
	if err := w.store.Holds(context.Background(), id, call, false); !errors.Is(err, toolapproval.ErrNotValid) {
		t.Fatalf("a claim of an archived conversation: %v", err)
	}
}

func TestRetireNamesTheClassesOfWhatExpired(t *testing.T) {
	w := newWorld(t)
	s := w.seat()
	w.ask(s.call("write_doc", `{"space_id":1,"path":"a.md","content":"x"}`))
	destructive := s.call("delete_doc", `{"space_id":1,"path":"b.md"}`)
	destructive.Class = "destructive"
	w.allowed(s, destructive)
	if got, err := w.store.Retire(context.Background(), s.conversation); err != nil || len(got) != 0 {
		t.Fatalf("retired %v, %v before anything expired", got, err)
	}
	w.now = w.now.Add(toolapproval.Life)
	got, err := w.store.Retire(context.Background(), s.conversation)
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []string{"destructive", "write"}) {
		t.Fatalf("retired %v, %v", got, err)
	}
	if got, err := w.store.Retire(context.Background(), s.conversation); err != nil || len(got) != 0 {
		t.Fatalf("retired %v, %v twice", got, err)
	}
}
