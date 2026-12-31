package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
)

func (w *world) isOwnerOnly(conversation int64) bool {
	w.t.Helper()
	return w.insert(`SELECT owner_only_content FROM conversations WHERE id = ?`, conversation) == 1
}

func (w *world) shareCameFirst(conversation int64) {
	w.t.Helper()
	w.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id = ?`, conversation)
	w.exec(fmt.Sprintf(`CREATE TRIGGER a_share_came_first BEFORE UPDATE OF owner_only_content ON conversations WHEN NEW.id = %d
		BEGIN SELECT RAISE(IGNORE); END`, conversation))
}

func TestAnOwnerOnlyChildsAnswerMarksItsParentOrIsWithheld(t *testing.T) {
	const secret = "the figure in the cloud file"
	for _, name := range []string{"read_child_conversation", "wait_conversations"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.childToken()
			job := w.insert(`SELECT id FROM conversation_children`)
			child := w.insert(`SELECT id FROM conversations WHERE origin = 'child:' || ?`, job)
			w.exec(`UPDATE conversation_children SET state = 'done', reply = ? WHERE id = ?`, secret, job)
			args := map[string]any{"id": job}
			if name == "wait_conversations" {
				args = map[string]any{"ids": []int64{job}}
			}
			withheld := func(when string) {
				t.Helper()
				code, out := w.call(w.aliceConv, name, args)
				if code != http.StatusForbidden || out["code"] != string(apierr.CodeConversationChildWithheld) || strings.Contains(fmt.Sprint(out), secret) {
					t.Fatalf("%s = %d %v, want conversation_child_withheld with no text", when, code, out)
				}
				if w.isOwnerOnly(w.aliceConv) {
					t.Fatalf("%s: a conversation others read was marked", when)
				}
			}

			if out := fmt.Sprint(w.ok(w.aliceConv, name, args)); !strings.Contains(out, secret) || w.isOwnerOnly(w.aliceConv) {
				t.Fatalf("an ordinary child: %s, parent marked %v", out, w.isOwnerOnly(w.aliceConv))
			}
			w.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, child)
			w.exec(`UPDATE conversation_children SET state = 'running', reply = '' WHERE id = ?`, job)
			if w.ok(w.aliceConv, name, args); w.isOwnerOnly(w.aliceConv) {
				t.Fatal("a child with no answer yet marked its parent")
			}
			w.exec(`UPDATE conversation_children SET state = 'done', reply = ? WHERE id = ?`, secret, job)
			if out := fmt.Sprint(w.ok(w.aliceConv, name, args)); !strings.Contains(out, secret) || !w.isOwnerOnly(w.aliceConv) {
				t.Fatalf("an owner-only child: %s, parent marked %v", out, w.isOwnerOnly(w.aliceConv))
			}
			w.exec(`UPDATE conversations SET owner_only_content = 0 WHERE id IN (?, ?)`, w.aliceConv, child)
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, child, w.bob, w.alice)
			if out := fmt.Sprint(w.ok(w.aliceConv, name, args)); !strings.Contains(out, "state:shared") || strings.Contains(out, secret) || w.isOwnerOnly(w.aliceConv) {
				t.Fatalf("a shared child under a private parent: %s", out)
			}
			if name == "wait_conversations" {
				began := time.Now()
				w.ok(w.aliceConv, name, map[string]any{"ids": []int64{job}, "seconds": 20})
				if waited := time.Since(began); waited > 10*time.Second {
					t.Fatalf("waited %s for a shared child, which has nothing more to give", waited)
				}
			}
			w.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, child)
			w.exec(`UPDATE conversations SET owner_only_content = 1, tools_held = 0 WHERE id = ?`, child)
			w.shareCameFirst(w.aliceConv)
			withheld("a parent shared at the same moment")
			w.exec(`DROP TRIGGER a_share_came_first`)
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, w.aliceConv, w.bob, w.alice)
			withheld("a shared parent")
		})
	}
}

func TestSearchHitsOfAnOwnerOnlyConversationMarkTheCaller(t *testing.T) {
	w := newWorld(t)
	src := &fakeTranscripts{text: map[int64]string{}}
	w.tools.SetConversations(conversations.New(w.db, nil))
	w.tools.o.Search.SetConversations(src)
	agentOf := func(conv int64) int64 { return w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, conv) }
	plain, private := w.conversation(w.one, w.alice), w.conversation(w.one, w.alice)
	src.text[agentOf(w.aliceConv)] = "nothing\n"
	src.text[agentOf(plain)] = "the walrus is plain\n"
	src.text[agentOf(private)] = "the zanzibar figure of a cloud file\n"
	w.exec(`UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, private)

	out := w.ok(w.aliceConv, "search_conversations", map[string]any{"query": "walrus"})
	if got := hits(out, "conversation_id"); len(got) != 1 || out["notice"] != nil || w.isOwnerOnly(w.aliceConv) {
		t.Fatalf("a plain hit = %v, marked %v", out, w.isOwnerOnly(w.aliceConv))
	}
	out = w.ok(w.aliceConv, "search_conversations", map[string]any{"query": "zanzibar"})
	if got := hits(out, "conversation_id"); len(got) != 1 || out["notice"] != ownerOnlyHitsNotice || !w.isOwnerOnly(w.aliceConv) {
		t.Fatalf("an owner-only hit = %v, marked %v", out, w.isOwnerOnly(w.aliceConv))
	}

	w.shareCameFirst(w.aliceConv)
	code, out := w.call(w.aliceConv, "search_conversations", map[string]any{"query": "zanzibar"})
	if code != http.StatusForbidden || strings.Contains(fmt.Sprint(out), "figure") {
		t.Fatalf("a caller shared by then = %d %v, want a refusal with no text", code, out)
	}
}

type historyRuntime struct {
	conversations.Runtime
	entries map[int64]string
}

func (r historyRuntime) Busy(context.Context, int64) (bool, error) { return false, nil }

func (r historyRuntime) Entries(_ context.Context, conversation, _ int64, _ int) (json.RawMessage, error) {
	entries, ok := r.entries[conversation]
	if !ok {
		return nil, errors.New("no such conversation")
	}
	return json.RawMessage(`{"entries":[` + entries + `]}`), nil
}

func TestSearchHitsOfAConversationNotClassifiedYetAreClassifiedFirst(t *testing.T) {
	const question = `{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"hi"}]}`
	const fileRead = `{"id":2,"kind":"pi.tool-result","model":[{"role":"toolResult","toolCallId":"f1","toolName":"read_file","isError":false,"content":[{"type":"text","text":"the figure"}]}]}`
	for name, tc := range map[string]struct {
		entries string
		marked  bool
	}{
		"clean history":      {question, false},
		"a file was read":    {question + "," + fileRead, true},
		"it can't be judged": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			src := &fakeTranscripts{text: map[int64]string{}}
			w.tools.SetConversations(conversations.New(w.db, nil))
			w.tools.o.Search.SetConversations(src)
			source := w.conversation(w.one, w.alice)
			agent := w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, source)
			src.text[agent] = "the zanzibar figure\n"
			src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, w.aliceConv)] = "nothing\n"
			w.exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, source)
			rt := historyRuntime{entries: map[int64]string{}}
			if tc.entries != "" {
				rt.entries[agent] = tc.entries
			}
			w.tools.SetConversations(conversations.New(w.db, func(context.Context) (conversations.Runtime, error) { return rt, nil }))

			out := w.ok(w.aliceConv, "search_conversations", map[string]any{"query": "zanzibar"})
			want, notice := 1, any(nil)
			switch {
			case tc.marked:
				notice = ownerOnlyHitsNotice
			case tc.entries == "":
				want, notice = 0, hitsLeftOutNotice
			}
			if got := hits(out, "conversation_id"); len(got) != want || out["notice"] != notice || w.isOwnerOnly(w.aliceConv) != tc.marked {
				t.Fatalf("hits = %v, caller marked %v; want %v", out, w.isOwnerOnly(w.aliceConv), tc.marked)
			}
		})
	}
}

func TestTheAnswerOfAChildThatCannotBeJudgedYetIsLeftOut(t *testing.T) {
	const secret = "the figure in the cloud file"
	w := newWorld(t)
	w.childToken()
	job := w.insert(`SELECT id FROM conversation_children`)
	child := w.insert(`SELECT id FROM conversations WHERE origin = 'child:' || ?`, job)
	w.exec(`UPDATE conversation_children SET state = 'done', reply = ? WHERE id = ?`, secret, job)
	w.exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, child)
	for name, args := range map[string]map[string]any{"read_child_conversation": {"id": job}, "wait_conversations": {"ids": []int64{job}}} {
		out := fmt.Sprint(w.ok(w.aliceConv, name, args))
		if strings.Contains(out, secret) || !strings.Contains(out, "state:not_ready") || w.isOwnerOnly(w.aliceConv) {
			t.Fatalf("%s = %s, parent marked %v", name, out, w.isOwnerOnly(w.aliceConv))
		}
	}
	settle := time.AfterFunc(time.Second, func() { w.exec(`UPDATE conversations SET owner_only_scan = 0 WHERE id = ?`, child) })
	defer settle.Stop()
	if out := fmt.Sprint(w.ok(w.aliceConv, "wait_conversations", map[string]any{"ids": []int64{job}, "seconds": 20})); !strings.Contains(out, secret) {
		t.Fatalf("the wait ended before the child could be judged: %s", out)
	}
}
