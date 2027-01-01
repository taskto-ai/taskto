package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/knowledge"
)

func (w *world) privateReads(conversation int64) int64 {
	w.t.Helper()
	return w.insert(`SELECT coalesce((SELECT CASE WHEN was_read = 1 THEN 2 WHEN files_sent = 1 OR unrecorded = 1 THEN 1 ELSE 0 END
		FROM conversation_private_reads WHERE conversation_id = ?), 1)`, conversation)
}

func (w *world) recorded(ws, user int64) int64 {
	w.t.Helper()
	return w.conversation(ws, user)
}

func (w *world) wantPrivateReads(conversation, want int64, when string) {
	w.t.Helper()
	if got := w.privateReads(conversation); got != want {
		w.t.Fatalf("%s: private_reads = %d, want %d", when, got, want)
	}
}

func (w *world) privateReadsFixture() {
	w.t.Helper()
	for space, text := range map[int64]string{w.alicePrivate: "kumquat salary", w.shared: "papaya roadmap"} {
		w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": space, "path": "note.md", "content": text})
	}
	w.ok(w.aliceConv, "create_card", map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal, "title": "kumquat card"})
	w.record(w.publishedApp(w.alicePrivate, "Mine"), w.alice, "kumquat record")
}

func TestReadingThePrivateSpaceIsRecordedAndNothingElseIs(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	w.wantPrivateReads(w.aliceConv, 0, "after writing only")

	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"read_doc", map[string]any{"space_id": w.shared, "path": "note.md"}},
		{"search_docs", map[string]any{"query": "papaya"}},
		{"search_docs", map[string]any{"query": "nothing", "space_id": w.alicePrivate}},
		{"list_spaces", map[string]any{}},
	} {
		conv := w.recorded(w.one, w.alice)
		w.ok(conv, c.tool, c.args)
		w.wantPrivateReads(conv, 0, c.tool)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"read_doc", map[string]any{"space_id": w.alicePrivate, "path": "note.md"}},
		{"doc_history", map[string]any{"space_id": w.alicePrivate, "path": "note.md"}},
		{"search_docs", map[string]any{"query": "kumquat"}},
		{"search_docs", map[string]any{"query": "kumquat", "space_id": w.alicePrivate}},
		{"search_cards", map[string]any{"query": "kumquat"}},
		{"search_records", map[string]any{"query": "kumquat"}},
		{"list_cards", map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal}},
	} {
		conv := w.recorded(w.one, w.alice)
		w.ok(conv, c.tool, c.args)
		w.wantPrivateReads(conv, 2, c.tool)
	}
	conv := w.recorded(w.one, w.alice)
	w.status(http.StatusNotFound, conv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "missing.md"})
	w.status(http.StatusNotFound, conv, "read_doc", map[string]any{"space_id": w.bobPrivate, "path": "note.md"})
	w.wantPrivateReads(conv, 0, "refused reads")
}

func TestAPictureOfThePrivateSpaceIsRecorded(t *testing.T) {
	w := newWorld(t)
	if _, err := w.kb.PutFile(t.Context(), w.space(w.alicePrivate, w.one), "seen.png", bytes.NewReader(w.pngBytes()), "",
		knowledge.Author{Name: "Alice", Email: "alice@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	conv := w.recorded(w.one, w.alice)
	if _, err := w.tools.CallContent(t.Context(), Caller{Workspace: w.one, User: w.alice, Conversation: conv}, "read_doc",
		json.RawMessage(`{"space_id":`+fmt.Sprint(w.alicePrivate)+`,"path":"seen.png"}`)); err != nil {
		t.Fatal(err)
	}
	w.wantPrivateReads(conv, 2, "a picture")
}

func TestACodingAgentsReadIsRecordedForItsOwnConversation(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	args := json.RawMessage(`{"space_id":` + fmt.Sprint(w.alicePrivate) + `,"path":"note.md"}`)
	for name, c := range map[string]Caller{
		"server worker":   {CLITurn: true},
		"paired computer": {OnComputer: true},
	} {
		c.Workspace, c.User, c.Conversation = w.one, w.alice, w.recorded(w.one, w.alice)
		if _, err := w.tools.CallContent(t.Context(), c, "read_doc", args); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w.wantPrivateReads(c.Conversation, 2, name)
	}
	w.wantPrivateReads(w.bobConv, 0, "another person's conversation")
}

func TestAPrivateReadThatCannotBeRecordedIsNotReleased(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	w.exec(`CREATE TRIGGER no_mark BEFORE INSERT ON conversation_private_reads BEGIN SELECT RAISE(ABORT, 'no'); END`)
	code, out := w.call(w.aliceConv, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "note.md"})
	raw, err := json.Marshal(out)
	if code < 500 || strings.Contains(string(raw), "kumquat") || err != nil {
		t.Fatalf("an unrecorded read = %d %s", code, raw)
	}
}

func TestAPrivateReadFollowsItsTextThroughAChildAndASearch(t *testing.T) {
	w := newWorld(t)
	w.childToken()
	job := w.insert(`SELECT id FROM conversation_children`)
	child := w.insert(`SELECT id FROM conversations WHERE origin = 'child:' || ?`, job)
	w.exec(`UPDATE conversation_children SET state = 'done', reply = 'an answer' WHERE id = ?`, job)
	w.ok(w.aliceConv, "read_child_conversation", map[string]any{"id": job})
	w.wantPrivateReads(w.aliceConv, 0, "a child that read nothing")
	w.exec(`UPDATE conversation_private_reads SET files_sent = 1 WHERE conversation_id = ?`, child)
	w.ok(w.aliceConv, "read_child_conversation", map[string]any{"id": job})
	w.wantPrivateReads(w.aliceConv, 1, "a child that may have read")

	src := &fakeTranscripts{text: map[int64]string{}}
	w.tools.SetConversations(conversations.New(w.db, nil))
	w.tools.o.Search.SetConversations(src)
	found, finder := w.recorded(w.one, w.alice), w.recorded(w.one, w.alice)
	src.text[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, found)] = "zanzibar figures\n"
	w.exec(`UPDATE conversations SET updated_at = '2030-01-01T00:00:00.000Z' WHERE id = ?`, found)
	w.exec(`UPDATE conversation_private_reads SET was_read = 1 WHERE conversation_id = ?`, found)
	if out := w.ok(finder, "search_conversations", map[string]any{"query": "zanzibar"}); len(hits(out, "conversation_id")) != 1 {
		t.Fatalf("the search found %v", out)
	}
	w.wantPrivateReads(finder, 2, "a search that found it")
}

func (w *world) refuseMarks() {
	w.t.Helper()
	w.exec(`CREATE TRIGGER no_mark BEFORE INSERT ON conversation_private_reads BEGIN SELECT RAISE(ABORT, 'no'); END`)
}

func TestAChangeThatReturnsStoredTextIsRecordedAndNotMadeWithoutARecord(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	invoices := map[string]any{"fields": map[string]any{"number": map[string]any{"type": "string"}}, "scope": "all"}
	w.ok(w.aliceConv, "declare_record_collection", map[string]any{"space_id": w.alicePrivate, "name": "invoices", "declaration": invoices})
	w.wantPrivateReads(w.aliceConv, 0, "after declaring a collection")
	create := map[string]any{"space_id": w.alicePrivate, "collection": "invoices", "client_key": "k", "fields": map[string]any{"number": "kumquat 1"}}
	card := w.insert(`SELECT id FROM cards WHERE title = 'kumquat card'`)
	comment := map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal, "card_id": card, "body": "noted"}
	block := map[string]any{"space_id": w.alicePrivate, "board_id": w.alicePersonal, "card_id": card, "version": w.insert(`SELECT version FROM cards WHERE id = ?`, card), "reason": "waiting"}

	first := w.recorded(w.one, w.alice)
	w.ok(first, "create_record", create)
	again := w.recorded(w.one, w.alice)
	create["fields"] = map[string]any{"number": "guess"}
	if got := w.ok(again, "create_record", create); !strings.Contains(fmt.Sprint(got), "kumquat 1") {
		t.Fatalf("a repeated key = %v, want the stored record", got)
	}
	w.wantPrivateReads(again, 2, "a repeated create")

	later := w.recorded(w.one, w.alice)
	w.refuseMarks()
	create["client_key"] = "other"
	for name, args := range map[string]map[string]any{"create_record": create, "set_blocked": block} {
		if code, _ := w.call(later, name, args); code < 500 {
			t.Fatalf("%s with no record of it = %d", name, code)
		}
	}
	if n := w.insert(`SELECT (SELECT count(*) FROM records WHERE data LIKE '%guess%') + (SELECT count(*) FROM cards WHERE blocked_reason IS NOT NULL)`); n != 0 {
		t.Fatalf("%d changes were made by calls that failed", n)
	}
	w.ok(later, "comment_card", comment)
}

func TestPublishingAnAppIsRecordedBeforeItRuns(t *testing.T) {
	w := newWorld(t)
	app := w.publishedApp(w.alicePrivate, "Mine")
	conv := w.recorded(w.one, w.alice)
	w.call(conv, "publish_app", map[string]any{"space_id": w.alicePrivate, "app_id": app, "version": 1})
	w.wantPrivateReads(conv, 2, "publish_app")
}

func TestEveryToolSaysWhatItReturnsOfThePrivateSpace(t *testing.T) {
	names := map[string]bool{}
	for _, d := range Definitions() {
		names[d.Name] = true
		rule := privateRules[d.Name]
		takesSpace := strings.Contains(string(d.InputSchema), `"space_id"`)
		personal := ownerOnlyPolicyOf(d.Name, json.RawMessage(`{"browser":"personal"}`))
		switch rule {
		case privateUndecided:
			t.Errorf("%s has no rule in private_reads.go: say whether its result can hold text of the owner's private space", d.Name)
		case readsSpace, writesSpace, findsInSpaces:
			if !takesSpace {
				t.Errorf("%s takes no space_id: it can't be recorded by its space", d.Name)
			}
			if changes := d.Class != ClassRead && rule != findsInSpaces; changes != (rule == writesSpace) {
				t.Errorf("%s of class %s is recorded at the wrong moment", d.Name, d.Class)
			}
		case ownerOnlyText:
			if personal == nil || !personal.marks {
				t.Errorf("%s doesn't make its chat owner-only", d.Name)
			}
		case notSpaceText:
			if takesSpace {
				t.Errorf("%s takes a space and says it returns nothing of one", d.Name)
			}
			if personal != nil && personal.marks {
				t.Errorf("%s makes its chat owner-only", d.Name)
			}
		}
	}
	for name := range privateRules {
		if !names[name] {
			t.Errorf("%s has a rule and is no tool", name)
		}
	}
}

func TestAToolWithNoRuleIsRecorded(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	const name = "unruled_probe"
	w.tools.tools[name] = w.tools.tools["read_doc"]
	k := &call{Caller: Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}, tool: name}
	if _, err := w.tools.tools[name](t.Context(), k, json.RawMessage(`{"space_id":`+fmt.Sprint(w.alicePrivate)+`,"path":"note.md"}`)); err != nil {
		t.Fatal(err)
	}
	w.wantPrivateReads(w.aliceConv, 2, name)
}

func TestEveryToolSaysWhatItsRecordedStepProves(t *testing.T) {
	want := map[privateRule]conversations.ToolReads{
		readsSpace: conversations.ToolReadsNamedSpace, writesSpace: conversations.ToolReadsNamedSpace, findsInSpaces: conversations.ToolReadsFoundSpaces,
		followsChats: conversations.ToolReadsChats, returnsNothingRead: conversations.ToolReadsNoSpace, ownerOnlyText: conversations.ToolReadsNoSpace, notSpaceText: conversations.ToolReadsNoSpace,
	}
	named := 0
	for _, d := range Definitions() {
		expected := want[privateRules[d.Name]]
		if slices.Contains(childChatTools, d.Name) {
			named++
			expected = conversations.ToolReadsChats
		}
		if got := HistoryReads(d.Name); got != expected || got == conversations.ToolReadsUnknown {
			t.Errorf("%s = %d, want %d", d.Name, got, expected)
		}
		if strings.HasSuffix(d.Name, "_conversation") && HistoryReads(d.Name) != conversations.ToolReadsChats {
			t.Errorf("%s works on another chat and is taken for a tool that brings no text of one", d.Name)
		}
	}
	if named != len(childChatTools) {
		t.Errorf("%d of the %d tools of child chats exist", named, len(childChatTools))
	}
	for _, gone := range []string{"insert_app_rows", "cli_turn", "team_answer_1", ""} {
		if got := HistoryReads(gone); got != conversations.ToolReadsUnknown {
			t.Errorf("%q, which no rule names, = %d", gone, got)
		}
	}
}

type olderChats struct {
	conversations.Runtime
	entries map[int64][]any
}

func (o olderChats) Busy(context.Context, int64) (bool, error) { return false, nil }

func (o olderChats) Entries(_ context.Context, agent, _ int64, _ int) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"entries": o.entries[agent]})
}

func TestTheServersRulesSettleWhatItsToolsReallyReturned(t *testing.T) {
	w := newWorld(t)
	w.privateReadsFixture()
	rt := olderChats{entries: map[int64][]any{}}
	svc := conversations.New(w.db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	w.tools.SetConversations(svc)
	wanted := map[int64]int64{}
	older := func(want int64, tool string, args map[string]any) {
		conv := w.recorded(w.one, w.alice)
		text, err := json.Marshal(w.ok(conv, tool, args))
		if err != nil {
			t.Fatal(err)
		}
		message := func(role string, more map[string]any) map[string]any {
			more["role"] = role
			return more
		}
		agent := w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, conv)
		rt.entries[agent] = []any{
			map[string]any{"id": 1, "kind": "pi.assistant", "model": []any{message("assistant", map[string]any{"content": []any{map[string]any{"type": "toolCall", "id": "c", "name": tool, "arguments": args}}})}},
			map[string]any{"id": 2, "kind": "pi.tool-result", "model": []any{message("toolResult", map[string]any{"toolCallId": "c", "toolName": tool, "isError": false, "content": []any{map[string]any{"type": "text", "text": string(text)}}})}},
		}
		w.exec(`DELETE FROM conversation_private_reads WHERE conversation_id = ?`, conv)
		w.exec(`INSERT INTO private_reads_to_settle (conversation_id) VALUES (?)`, conv)
		wanted[conv] = want
	}
	older(0, "read_doc", map[string]any{"space_id": w.shared, "path": "note.md"})
	older(2, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "note.md"})
	for _, tool := range []string{"search_docs", "search_cards", "search_records"} {
		older(2, tool, map[string]any{"query": "kumquat"})
		older(0, tool, map[string]any{"query": "nowhere to be found"})
	}
	older(0, "search_docs", map[string]any{"query": "papaya"})
	older(0, "write_doc", map[string]any{"space_id": w.alicePrivate, "path": "new.md", "content": "mine"})

	svc.StartLegacyClassification()
	deadline := time.Now().Add(20 * time.Second)
	for w.insert(`SELECT count(*) FROM private_reads_to_settle`) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the older chats were not settled")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for conv, want := range wanted {
		w.wantPrivateReads(conv, want, fmt.Sprint(rt.entries[w.insert(`SELECT agent_id FROM conversations WHERE id = ?`, conv)]))
	}
}
