package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

var readsOfTestTools = map[string]ToolReads{
	"read_doc":                ToolReadsNamedSpace,
	"update_card":             ToolReadsNamedSpace,
	"duplicate_app":           ToolReadsNamedSpace,
	"search_docs":             ToolReadsFoundSpaces,
	"search_conversations":    ToolReadsChats,
	"open_conversation":       ToolReadsChats,
	"read_child_conversation": ToolReadsChats,
	"write_doc":               ToolReadsNoSpace,
	"list_spaces":             ToolReadsNoSpace,
	"read_mail":               ToolReadsNoSpace,
}

type settleEnv struct {
	citationEnv
	private, shared int64
}

func newSettleEnv(t *testing.T) settleEnv {
	t.Helper()
	c := newCitationEnv(t)
	c.svc.SetToolReads(func(tool string) ToolReads { return readsOfTestTools[tool] })
	s := settleEnv{citationEnv: c}
	if err := c.db.QueryRow(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, c.ws, c.owner.id).Scan(&s.private); err != nil {
		t.Fatal(err)
	}
	if err := c.db.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, c.ws).Scan(&s.shared); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s settleEnv) run(query string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s settleEnv) unrecorded(id int64) {
	s.t.Helper()
	s.run(`DELETE FROM conversation_private_reads WHERE conversation_id = ?`, id)
	s.run(`INSERT INTO private_reads_to_settle (conversation_id) VALUES (?)`, id)
}

func (s settleEnv) old(entries ...string) Conversation {
	s.t.Helper()
	conv := s.owner.create(s.ws, nil)
	s.run(`UPDATE conversations SET has_messages = 1 WHERE id = ?`, conv.ID)
	s.transcript(conv, entries...)
	s.unrecorded(conv.ID)
	return conv
}

func (s settleEnv) queued(id int64) bool {
	s.t.Helper()
	queued, err := s.svc.readsToSettle(s.t.Context(), id)
	if err != nil {
		s.t.Fatal(err)
	}
	return queued
}

func (s settleEnv) wantSettled(conv Conversation, want PrivateReads) {
	s.t.Helper()
	if got, queued := s.privateReads(conv.ID), s.queued(conv.ID); got != want || queued {
		s.t.Fatalf("private reads = %s, still queued %v; want %s and settled", got, queued, want)
	}
}

func (s settleEnv) busy(conv Conversation, busy bool) {
	s.t.Helper()
	s.rt.mu.Lock()
	defer s.rt.mu.Unlock()
	s.rt.busy = map[int64]bool{conv.agentIDForTest(s.t, s.env): busy}
}

func toolCall(id int, call, tool string, args any) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{
			textPart("looking"), map[string]any{"type": "toolCall", "id": call, "name": tool, "arguments": args},
		}},
	}})
}

func toolAnswer(id int, call, tool, text string, failed bool) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": call, "toolName": tool, "isError": failed, "content": []any{textPart(text)}},
	}})
}

func step(tool string, args any, text string, failed bool) []string {
	return []string{legacyQuestion(1), toolCall(2, "c1", tool, args), toolAnswer(3, "c1", tool, text, failed), legacyReply(4, "done")}
}

func noteIn(id int64) map[string]any { return map[string]any{"space_id": id, "path": "note.md"} }

func foundIn(spaces ...int64) string {
	hits := []any{}
	for _, id := range spaces {
		hits = append(hits, map[string]any{"space_id": id, "snippet": "s"})
	}
	text, err := json.Marshal(map[string]any{"results": hits})
	if err != nil {
		panic(err)
	}
	return string(text)
}

func TestAnOlderChatIsSettledFromItsRecordedSteps(t *testing.T) {
	s := newSettleEnv(t)
	input := func(data map[string]any) []string {
		return []string{entryLine(map[string]any{"id": 1, "kind": "taskto.input", "data": data, "model": []any{map[string]any{"role": "user", "content": "hi"}}}), legacyReply(2, "hello")}
	}
	proven := map[string][]string{
		"only words":                       {legacyQuestion(1), legacyReply(2, "hello")},
		"a prompt the server sent":         {`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"go"}]}`, legacyReply(2, "hello")},
		"a note and a summary":             {legacyQuestion(1), legacyReply(2, "hello"), `{"id":3,"kind":"taskto.note","data":{"text":"n"}}`, `{"id":4,"kind":"pi.compaction","model":[{"role":"user","content":"summary"}]}`},
		"a shared document":                step("read_doc", noteIn(s.shared), "text", false),
		"a shared document that is gone":   step("read_doc", noteIn(s.shared), "not found", true),
		"a search that found shared":       step("search_docs", map[string]any{"query": "q"}, foundIn(s.shared), false),
		"a search that found nothing":      step("search_docs", map[string]any{"query": "q", "space_id": s.private}, foundIn(), false),
		"a failed search of a shared one":  step("search_docs", map[string]any{"query": "q", "space_id": s.shared}, "off", true),
		"writing to the private space":     step("write_doc", noteIn(s.private), "{}", false),
		"a tool that returns no space":     step("list_spaces", map[string]any{}, "{}", false),
		"a model that isn't a coding tool": input(map[string]any{"v": 1, "author": 1, "provider": "w1-gateway"}),
	}
	read := map[string][]string{
		"a private document":              step("read_doc", noteIn(s.private), "text", false),
		"a change that returns its card":  step("update_card", noteIn(s.private), "{}", false),
		"an app copied into the space":    step("duplicate_app", map[string]any{"space_id": s.shared, "destination_space_id": s.private}, "{}", false),
		"a name Go reads in any case":     step("read_doc", map[string]any{"Space_ID": s.private}, "text", false),
		"a search that found it":          step("search_docs", map[string]any{"query": "q"}, foundIn(s.shared, s.private), false),
		"a read beside a coding turn":     append(step("read_doc", noteIn(s.private), "text", false), cliResultEntry(5, "x")),
		"a read before a linked chat":     append(step("read_doc", noteIn(s.private), "text", false), linkedInput(5, 9999)),
		"a read beside an unknown record": append(step("read_doc", noteIn(s.private), "text", false), `{"id":5,"kind":"some.other"}`),
	}
	unknown := map[string][]string{
		"a coding turn":                       {legacyQuestion(1), toolCall(2, "k1", "cli_turn", map[string]any{}), cliResultEntry(3, "· Claude Code ran ls"), legacyReply(4, "done")},
		"a coding turn that never ended":      {legacyQuestion(1), toolCall(2, "k1", "cli_turn", map[string]any{})},
		"a message sent to a coding agent":    input(map[string]any{"v": 1, "author": 1, "provider": "cli-claude"}),
		"a continued coding turn":             {legacyQuestion(1), `{"id":2,"kind":"taskto.cli-continuation"}`},
		"a linked chat":                       {linkedInput(1, 9999), legacyReply(2, "hello")},
		"a search of chats":                   step("search_conversations", map[string]any{"query": "q"}, `{"results":[]}`, false),
		"a child chat":                        step("open_conversation", map[string]any{"key": "k"}, "{}", false),
		"a child's answer":                    step("read_child_conversation", map[string]any{"id": 1}, `{"children":[]}`, false),
		"an attached file":                    input(map[string]any{"v": 1, "author": 1, "files": []any{map[string]any{"path": "a"}}}),
		"a message about a private file":      input(map[string]any{"v": 1, "author": 1, "cited": true}),
		"a tool no rule knows":                step("insert_app_rows", noteIn(s.shared), "{}", false),
		"a private read that failed":          step("read_doc", noteIn(s.private), "busy", true),
		"a read that names no space":          step("read_doc", map[string]any{"path": "note.md"}, "text", false),
		"a read whose space can't be read":    step("read_doc", map[string]any{"space_id": "one"}, "text", false),
		"arguments that can't be read":        step("read_doc", "x", "text", false),
		"a search that failed":                step("search_docs", map[string]any{"query": "q"}, "off", true),
		"a search result that can't be read":  step("search_docs", map[string]any{"query": "q"}, "cut {", false),
		"a search result with no space":       step("search_docs", map[string]any{"query": "q"}, `{"results":[{"snippet":"s"}]}`, false),
		"a search result without its results": step("search_docs", map[string]any{"query": "q"}, `{"mode":"text"}`, false),
		"a result with no call":               {legacyQuestion(1), toolAnswer(2, "c1", "read_doc", "text", false)},
		"a call with no result":               {legacyQuestion(1), toolCall(2, "c1", "read_doc", noteIn(s.shared))},
		"a result of another tool":            {legacyQuestion(1), toolCall(2, "c1", "read_doc", noteIn(s.shared)), toolAnswer(3, "c1", "search_docs", foundIn(), false)},
		"one id for two calls":                {legacyQuestion(1), toolCall(2, "c1", "read_doc", noteIn(s.private)), toolCall(3, "c1", "read_doc", noteIn(s.shared)), toolAnswer(4, "c1", "read_doc", "text", false)},
		"an entry of an unknown kind":         {legacyQuestion(1), `{"id":2,"kind":"some.other"}`},
		"a message of an unknown role":        {legacyQuestion(1), `{"id":2,"kind":"pi.user","model":[{"role":"tool","content":"x"}]}`},
		"an entry that can't be read":         {legacyQuestion(1), `{"id":2,"kind":"pi.assistant","model":"x"}`},
		"calls that can't be read":            {legacyQuestion(1), `{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","content":{"a":1}}]}`},
		"no history for its messages":         {},
	}
	chats := map[PrivateReads]map[string]Conversation{}
	for want, cases := range map[PrivateReads]map[string][]string{PrivateReadsNone: proven, PrivateReadsRead: read, PrivateReadsPossible: unknown} {
		chats[want] = map[string]Conversation{}
		for name, entries := range cases {
			chats[want][name] = s.old(entries...)
		}
	}
	s.sweep()
	for want, cases := range chats {
		for name, conv := range cases {
			if got, queued := s.privateReads(conv.ID), s.queued(conv.ID); got != want || queued {
				t.Errorf("%s = %s, still queued %v; want %s and settled", name, got, queued, want)
			}
		}
	}
}

func TestWhereAnOlderChatCameFromCanLeaveItUnknown(t *testing.T) {
	s := newSettleEnv(t)
	plain := []string{legacyQuestion(1), legacyReply(2, "hello")}
	start := func(kind string, n int, space int64) Conversation {
		o := Origin{Kind: kind, Key: fmt.Sprintf("%s:%d", kind, n)}
		if kind == "app" {
			o.SpaceID, o.AppID = space, 5
		} else {
			o.RoutineID = 5
		}
		started, err := s.svc.Start(t.Context(), Start{Workspace: s.ws, User: s.owner.id, Prompt: "go", PromptSpace: s.shared, Origin: o})
		if err != nil {
			t.Fatal(err)
		}
		s.transcript(started.Conversation, plain...)
		s.unrecorded(started.Conversation.ID)
		return started.Conversation
	}
	private, shared, routine := start("app", 1, s.private), start("app", 2, s.shared), start("routine", 3, 0)
	parent, child, bound := s.old(plain...), s.old(plain...), s.old(plain...)
	s.asChildOf(parent, child, 71)
	s.run(`INSERT INTO skill_folders (conversation_id, space_id, generation, folder) VALUES (?, ?, 1, 'work')`, bound.ID, s.shared)
	s.sweep()
	for _, c := range []struct {
		name string
		conv Conversation
		want PrivateReads
	}{
		{"an app of the private space", private, PrivateReadsRead},
		{"an app whose prompt may be private", shared, PrivateReadsPossible},
		{"a routine", routine, PrivateReadsNone},
		{"a parent", parent, PrivateReadsPossible},
		{"a child", child, PrivateReadsPossible},
		{"a skill folder", bound, PrivateReadsPossible},
	} {
		if got := s.privateReads(c.conv.ID); got != c.want || s.queued(c.conv.ID) {
			t.Errorf("%s = %s, want %s and settled", c.name, got, c.want)
		}
	}
}

func TestAnOlderChatStaysUnknownWithoutTheRulesOrThePrivateSpace(t *testing.T) {
	s := newSettleEnv(t)
	shared := step("read_doc", noteIn(s.shared), "text", false)
	s.svc.SetToolReads(nil)
	ruleless := s.old(shared...)
	s.sweep()
	s.wantSettled(ruleless, PrivateReadsPossible)

	s.svc.SetToolReads(func(tool string) ToolReads { return readsOfTestTools[tool] })
	spaceless := s.old(shared...)
	s.run(`DELETE FROM spaces WHERE id = ?`, s.private)
	s.sweep()
	s.wantSettled(spaceless, PrivateReadsPossible)
}

func TestACallAndItsResultAreMatchedAcrossPages(t *testing.T) {
	s := newSettleEnv(t)
	history := func(space int64) []string {
		entries := []string{legacyQuestion(1), toolCall(2, "c1", "read_doc", noteIn(space))}
		for i := 3; i < exportPage+3; i++ {
			entries = append(entries, fmt.Sprintf(`{"id":%d,"kind":"taskto.note","data":{"text":"n"}}`, i))
		}
		return append(entries, toolAnswer(exportPage+3, "c1", "read_doc", "text", false))
	}
	private, shared := s.old(history(s.private)...), s.old(history(s.shared)...)
	s.sweep()
	s.wantSettled(private, PrivateReadsRead)
	s.wantSettled(shared, PrivateReadsNone)
}

func TestAChatInUseIsNotSettledAsNoneUntilItIsQuiet(t *testing.T) {
	s := newSettleEnv(t)
	conv := s.old(legacyQuestion(1), legacyReply(2, "hello"))
	s.busy(conv, true)
	s.sweep()
	if got := s.privateReads(conv.ID); got != PrivateReadsPossible || !s.queued(conv.ID) {
		t.Fatalf("a busy chat = %s, queued %v; want it to wait", got, s.queued(conv.ID))
	}
	s.busy(conv, false)
	s.sweep()
	s.wantSettled(conv, PrivateReadsNone)
}

func TestAnOpenReadInABusyChatWaitsForItsResult(t *testing.T) {
	s := newSettleEnv(t)
	for _, tc := range []struct {
		space int64
		want  PrivateReads
	}{
		{s.shared, PrivateReadsNone},
		{s.private, PrivateReadsRead},
	} {
		entries := step("read_doc", noteIn(tc.space), "text", false)
		conv := s.old(entries[:2]...)
		s.busy(conv, true)
		s.sweep()
		if got := s.privateReads(conv.ID); got != PrivateReadsPossible || !s.queued(conv.ID) {
			t.Fatalf("open read = %s, queued %v; want it to wait", got, s.queued(conv.ID))
		}
		s.transcript(conv, entries...)
		s.busy(conv, false)
		s.sweep()
		s.wantSettled(conv, tc.want)
	}
}

func TestAConfirmedPrivateReadCountsWhileTheChatIsBusy(t *testing.T) {
	s := newSettleEnv(t)
	entries := step("read_doc", noteIn(s.private), "text", false)
	conv := s.old(entries[:3]...)
	s.busy(conv, true)
	s.sweep()
	s.wantSettled(conv, PrivateReadsRead)
}

func TestAHistoryThatGrewWhileItWasReadIsNotSettledAsNone(t *testing.T) {
	s := newSettleEnv(t)
	conv := s.old(legacyQuestion(1), legacyReply(2, "hello"))
	agent := conv.agentIDForTest(t, s.env)
	var reads atomic.Int64
	s.rt.setOnRead(func(op string) {
		if op != "entries" || reads.Add(1) != 2 {
			return
		}
		s.rt.mu.Lock()
		defer s.rt.mu.Unlock()
		for _, entry := range step("read_doc", noteIn(s.private), "text", false)[1:] {
			s.rt.rawEntries[agent] = append(s.rt.rawEntries[agent], json.RawMessage(entry))
		}
		s.rt.rawEntries[agent] = append(s.rt.rawEntries[agent], json.RawMessage(legacyReply(9, "later")))
	})
	s.sweep()
	if got := s.privateReads(conv.ID); got == PrivateReadsNone {
		t.Fatal("a history that grew during the scan was settled as none")
	}
	s.sweep()
	s.wantSettled(conv, PrivateReadsRead)
}

func TestSettlingKeepsWhatWasRecordedSinceTheUpgrade(t *testing.T) {
	s := newSettleEnv(t)
	plain := []string{legacyQuestion(1), legacyReply(2, "hello")}
	sent, read := s.old(plain...), s.old(plain...)
	s.notePrivateReads(sent.ID, PrivateReadsPossible)
	s.notePrivateReads(read.ID, PrivateReadsRead)
	s.sweep()
	s.wantSettled(sent, PrivateReadsPossible)
	s.wantSettled(read, PrivateReadsRead)
	marks, err := privateMarksOf(t.Context(), s.db, sent.ID)
	if err != nil || marks != (privateMarks{filesSent: true}) {
		t.Fatalf("after files were sent = %+v, %v; want only that cause left", marks, err)
	}
	later := s.owner.create(s.ws, nil)
	s.notePrivateReads(later.ID, PrivateReadsPossible)
	if err := s.svc.recordReadsProof(t.Context(), later.ID, provenRead); err != nil {
		t.Fatal(err)
	}
	if got := s.privateReads(later.ID); got != PrivateReadsPossible {
		t.Fatalf("a chat that isn't in the queue was changed to %s", got)
	}
}

func TestOneReadOfAHistorySettlesBothQuestionsAndItIsNotReadAgain(t *testing.T) {
	s := newSettleEnv(t)
	entries := step("read_doc", noteIn(s.shared), "text", false)
	both, one := s.old(entries...), s.old(entries...)
	s.unclassify(both.ID)
	var reads atomic.Int64
	s.rt.setOnRead(func(op string) {
		if op == "entries" {
			reads.Add(1)
		}
	})
	s.sweep()
	s.wantSettled(both, PrivateReadsNone)
	s.settled(both, false)
	s.wantSettled(one, PrivateReadsNone)
	if n := reads.Load(); n != 5 {
		t.Fatalf("%d pages were read for two chats of one page; want 2 histories and 3 looks at their ends", n)
	}
	s.sweep()
	if n := reads.Load(); n != 5 {
		t.Fatalf("settled chats were read again: %d pages", n)
	}
	if len(s.svc.histories) != 0 {
		t.Fatalf("%d histories are still in memory", len(s.svc.histories))
	}
}

func TestAnOlderChatIsNotSettledWhileTheRuntimeIsDownAndStaysUnknownWhenItsHistoryIsBroken(t *testing.T) {
	s := newSettleEnv(t)
	conv := s.old(legacyQuestion(1), legacyReply(2, "hello"))
	fail := func(err error) {
		s.rt.mu.Lock()
		defer s.rt.mu.Unlock()
		s.rt.err = err
	}
	fail(fmt.Errorf("the runtime is down"))
	if err := s.svc.classifyPending(t.Context()); err == nil || !s.queued(conv.ID) {
		t.Fatalf("with no runtime: %v, queued %v", err, s.queued(conv.ID))
	}
	fail(&agentrt.StatusError{Code: http.StatusNotFound})
	for range maxUnreadable {
		if !s.queued(conv.ID) {
			t.Fatal("given up too early")
		}
		s.sweep()
	}
	fail(nil)
	s.wantSettled(conv, PrivateReadsPossible)
	if s.isOwnerOnly(conv.ID) {
		t.Fatal("a chat that was classified already was closed to others")
	}
}

func TestTheShareDialogStopsWarningAboutASettledChat(t *testing.T) {
	s := newSettleEnv(t)
	reader := s.invite(s.owner, s.ws, "reader@example.com")
	clean, dirty := s.old(step("read_doc", noteIn(s.shared), "text", false)...), s.old(step("read_doc", noteIn(s.private), "text", false)...)
	answer := func(conv Conversation) ShareAvailability {
		return decode[ShareAvailability](t, s.owner.expect(http.StatusOK, http.MethodGet, path(s.ws, fmt.Sprintf("/%d/share-availability", conv.ID)), nil))
	}
	share := func(conv Conversation) (string, map[string]any) {
		return path(s.ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": RoleViewer}
	}
	if got := answer(clean); got.PrivateReads != PrivateReadsPossible {
		t.Fatalf("before the pass = %+v", got)
	}
	if !s.queued(clean.ID) {
		t.Fatal("reading the answer settled the chat")
	}
	to, body := share(clean)
	s.owner.expectCode(http.StatusConflict, "conversation_private_reads_unseen", http.MethodPut, to, body)
	s.sweep()
	if got := answer(clean); got.PrivateReads != PrivateReadsNone || len(got.PrivateReadsCauses) != 0 {
		t.Fatalf("a clean chat after the pass = %+v", got)
	}
	s.owner.expect(http.StatusOK, http.MethodPut, to, body)
	if got := answer(dirty); got.PrivateReads != PrivateReadsRead {
		t.Fatalf("a chat that read = %+v", got)
	}
	to, body = share(dirty)
	s.owner.expectCode(http.StatusConflict, "conversation_private_reads_unseen", http.MethodPut, to, body)
}

func TestALongQueueIsWalkedInOrderInBoundedBatches(t *testing.T) {
	const chats = 50_000
	s := newSettleEnv(t)
	s.run(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?3)
		INSERT INTO conversations (workspace_id, owner_id, agent_id, title, owner_only_scan) SELECT ?1, ?2, 1000000 + i, 'Older', i % 2 FROM n`, s.ws, s.owner.id, chats)
	s.run(`INSERT INTO private_reads_to_settle (conversation_id) SELECT id FROM conversations WHERE agent_id % 3 = 0`)
	var want int
	if err := s.db.QueryRow(`SELECT count(*) FROM conversations WHERE owner_only_scan = 1 OR id IN (SELECT conversation_id FROM private_reads_to_settle)`).Scan(&want); err != nil {
		t.Fatal(err)
	}
	began, seen, after := time.Now(), map[int64]bool{}, int64(0)
	for {
		batch, err := s.svc.pendingScans(t.Context(), false, after)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) == 0 {
			break
		}
		if len(batch) > classifyBatch {
			t.Fatalf("listed %d chats in one batch, want at most %d", len(batch), classifyBatch)
		}
		for _, p := range batch {
			if p.id <= after || seen[p.id] {
				t.Fatalf("conversation %d came again or out of order", p.id)
			}
			seen[p.id], after = true, p.id
		}
	}
	took := time.Since(began)
	if len(seen) != want {
		t.Fatalf("%d of %d chats were listed", len(seen), want)
	}
	t.Logf("%d chats listed in %s", want, took)
}

func TestPendingScansSeekPastTheCursorInBothQueues(t *testing.T) {
	s := newSettleEnv(t)
	rows, err := s.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+pendingScansSQL, 1000, false, classifyBatch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(steps, "\n")
	for _, seek := range []string{"conversations_owner_only_scan (id>?)", "SEARCH q USING INTEGER PRIMARY KEY (rowid>?)"} {
		if !strings.Contains(plan, seek) {
			t.Errorf("missing %q in the query plan:\n%s", seek, plan)
		}
	}
}
