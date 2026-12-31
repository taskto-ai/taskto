package conversations

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	earlyAnswer = "an answer written before any private page was read"
	quotedPage  = "a paragraph quoted from the signed-in page"
	question    = "what is on the page"
)

func legacyQuestion(id int) string {
	return fmt.Sprintf(`{"id":%d,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":%q}]}`, id, question)
}

func legacyReply(id int, text string) string {
	return fmt.Sprintf(`{"id":%d,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":%q}]}]}`, id, text)
}

func browserCall(id int, call string, args map[string]any) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{
			map[string]any{"type": "toolCall", "id": call, "name": "browser_snapshot", "arguments": args},
		}},
	}})
}

func resultEntry(id int, call, tool string) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": call, "toolName": tool, "isError": false,
			"content": []any{textPart(quotedPage)}, "details": map[string]any{"page": quotedPage}},
	}})
}

func cliResultEntry(id int, transcript string) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": "k1", "toolName": "cli_turn", "isError": false,
			"content": []any{textPart("done")}, "details": map[string]any{"transcript": transcript}},
	}})
}

type legacyEnv struct {
	citationEnv
	reader  *client
	current Conversation
}

func newLegacyEnv(t *testing.T, entries ...string) legacyEnv {
	t.Helper()
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	current := c.owner.create(c.ws, nil)
	c.transcript(current, entries...)
	c.addViewer(current, reader)
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, current.ID); err != nil {
		t.Fatal(err)
	}
	return legacyEnv{c, reader, current}
}

func (l legacyEnv) state() (scan, marked bool, hold sql.NullInt64) {
	l.t.Helper()
	if err := l.db.QueryRow(`SELECT owner_only_scan, owner_only_content, reader_hold_from FROM conversations WHERE id = ?`, l.current.ID).Scan(&scan, &marked, &hold); err != nil {
		l.t.Fatal(err)
	}
	return scan, marked, hold
}

func (l legacyEnv) classify() {
	l.t.Helper()
	if err := l.svc.classifyPending(l.t.Context()); err != nil {
		l.t.Fatal(err)
	}
}

func (l legacyEnv) readerSees() (messages, entries, transcript, search string) {
	l.t.Helper()
	messages = l.reader.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/messages", l.current.ID)), nil).Body.String()
	entries = l.reader.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/entries", l.current.ID)), nil).Body.String()
	text, err := l.svc.SharedTranscript(l.t.Context(), l.ws, l.reader.id, l.current.ID)
	if err != nil {
		l.t.Fatal(err)
	}
	found := l.reader.expect(http.StatusOK, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/conversations/search-shared", l.ws), map[string]any{"q": "paragraph"}).Body.String()
	return messages, entries, text, found
}

func (l legacyEnv) eachView(f func(where, body string)) {
	l.t.Helper()
	messages, entries, transcript, search := l.readerSees()
	f("messages", messages)
	f("entries", entries)
	f("transcript", transcript)
	f("search", search)
}

var contaminated = map[string][]string{
	"file source": {legacyQuestion(1), legacyReply(2, earlyAnswer), resultEntry(3, "f1", "read_file"), legacyReply(4, quotedPage)},
	"mail":        {legacyQuestion(1), legacyReply(2, earlyAnswer), resultEntry(3, "m1", "read_mail"), legacyReply(4, quotedPage)},
	"personal browser": {legacyQuestion(1), legacyReply(2, earlyAnswer),
		browserCall(3, "b1", map[string]any{"browser": "personal"}), resultEntry(4, "b1", "browser_snapshot"), legacyReply(5, quotedPage)},
	"browser with no choice named": {legacyQuestion(1), legacyReply(2, earlyAnswer),
		browserCall(3, "b1", map[string]any{}), resultEntry(4, "b1", "browser_snapshot"), legacyReply(5, quotedPage)},
	"browser result with no call": {legacyQuestion(1), legacyReply(2, earlyAnswer), resultEntry(3, "gone", "browser_snapshot"), legacyReply(4, quotedPage)},
	"CLI file read":               {legacyQuestion(1), legacyReply(2, earlyAnswer), cliResultEntry(3, "· Claude Code used mcp__taskto__read_file"), legacyReply(4, quotedPage)},
}

func TestAnUnclassifiedSharedConversationShowsItsReadersOnlyTheQuestions(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer))
	l.eachView(func(where, body string) {
		if strings.Contains(body, earlyAnswer) {
			t.Fatalf("the reader's %s carries a reply before the conversation was classified: %s", where, body)
		}
	})
	messages, _, _, _ := l.readerSees()
	if !strings.Contains(messages, question) {
		t.Fatalf("the reader lost the question: %s", messages)
	}
}

func TestClassifyingACleanLegacyConversationShowsItsRepliesAgain(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer),
		browserCall(3, "b1", map[string]any{"browser": "testing"}), resultEntry(4, "b1", "browser_snapshot"), legacyReply(5, "the test page loaded"))
	l.classify()

	scan, marked, hold := l.state()
	if scan || marked || hold.Valid {
		t.Fatalf("a conversation with only the testing browser = scan %v, marked %v, hold %v; want classified clean", scan, marked, hold)
	}
	messages, _, _, _ := l.readerSees()
	if !strings.Contains(messages, earlyAnswer) || !strings.Contains(messages, "the test page loaded") {
		t.Fatalf("the reader's messages after a clean classification = %s", messages)
	}
}

func TestAClassifiedLegacyConversationHidesTheRepliesFromTheFirstPrivateResultOn(t *testing.T) {
	for name, entries := range contaminated {
		t.Run(name, func(t *testing.T) {
			l := newLegacyEnv(t, entries...)
			l.classify()

			scan, marked, hold := l.state()
			if scan || !marked || !hold.Valid {
				t.Fatalf("classified = scan %v, marked %v, hold %v; want marked with a hold", scan, marked, hold)
			}
			l.eachView(func(where, body string) {
				if strings.Contains(body, quotedPage) {
					t.Fatalf("the reader's %s carries the page's text: %s", where, body)
				}
			})
			messages, entriesBody, transcript, _ := l.readerSees()
			for where, body := range map[string]string{"messages": messages, "entries": entriesBody, "transcript": transcript} {
				if !strings.Contains(body, earlyAnswer) || !strings.Contains(body, question) {
					t.Fatalf("the reader's %s lost what came before the private result: %s", where, body)
				}
			}
			mine := l.owner.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/entries", l.current.ID)), nil).Body.String()
			if !strings.Contains(mine, quotedPage) {
				t.Fatalf("the owner lost their own reply: %s", mine)
			}
		})
	}
}

func TestTheFirstPrivateResultIsWhereTheHoldStarts(t *testing.T) {
	l := newLegacyEnv(t, contaminated["personal browser"]...)
	l.classify()
	if _, _, hold := l.state(); hold.Int64 != 4 {
		t.Fatalf("hold = %v, want the result's entry, 4", hold)
	}
	l = newLegacyEnv(t, contaminated["browser result with no call"]...)
	l.classify()
	if _, _, hold := l.state(); hold.Int64 != 3 {
		t.Fatalf("hold = %v, want the result's entry, 3", hold)
	}
}

func TestAReplyAfterTheHoldNeverReachesAReaderEvenFromTheSameEntryAsTheResult(t *testing.T) {
	same := entryLine(map[string]any{"id": 3, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{map[string]any{"type": "toolCall", "id": "f1", "name": "read_file", "arguments": map[string]any{}}}},
		map[string]any{"role": "toolResult", "toolCallId": "f1", "toolName": "read_file", "isError": false, "content": []any{textPart(quotedPage)}},
		map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{textPart(quotedPage + " again")}},
	}})
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer), same)
	l.classify()
	l.eachView(func(where, body string) {
		if strings.Contains(body, quotedPage) {
			t.Fatalf("the reader's %s carries the page's text: %s", where, body)
		}
	})
}

func TestAnUnclassifiedConversationStaysHiddenWhenTheScanCannotRun(t *testing.T) {
	l := newLegacyEnv(t, contaminated["file source"]...)
	l.rt.mu.Lock()
	l.rt.err = fmt.Errorf("the runtime is down")
	l.rt.mu.Unlock()
	if err := l.svc.classifyPending(t.Context()); err == nil {
		t.Fatal("a scan that could not read the history succeeded")
	}
	l.rt.mu.Lock()
	l.rt.err = nil
	l.rt.mu.Unlock()
	if scan, marked, _ := l.state(); !scan || marked {
		t.Fatalf("after a failed scan: scan %v, marked %v; want still pending", scan, marked)
	}
	l.eachView(func(where, body string) {
		if strings.Contains(body, quotedPage) || strings.Contains(body, earlyAnswer) {
			t.Fatalf("the reader's %s shows content of a conversation that is still unclassified: %s", where, body)
		}
	})
}

func TestTheSweepClassifiesSharedConversationsBeforeTheOthers(t *testing.T) {
	l := newLegacyEnv(t, contaminated["file source"]...)
	unshared := l.owner.create(l.ws, nil)
	l.transcript(unshared, contaminated["personal browser"]...)
	if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, unshared.ID); err != nil {
		t.Fatal(err)
	}
	shared, err := l.svc.pendingScans(t.Context(), true, 0)
	if err != nil || len(shared) != 1 || shared[0].id != l.current.ID {
		t.Fatalf("pending shared conversations = %+v, %v", shared, err)
	}
	l.classify()
	for _, id := range []int64{l.current.ID, unshared.ID} {
		var scan, marked bool
		if err := l.db.QueryRow(`SELECT owner_only_scan, owner_only_content FROM conversations WHERE id = ?`, id).Scan(&scan, &marked); err != nil {
			t.Fatal(err)
		}
		if scan || !marked {
			t.Fatalf("conversation %d = scan %v, marked %v after the sweep", id, scan, marked)
		}
	}
}

func TestAConversationThatLeftTheSweepNoLongerNeedsAScan(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1))
	l.classify()
	var reads atomic.Int64
	l.rt.setOnRead(func(op string) {
		if op == "entries" {
			reads.Add(1)
		}
	})
	l.classify()
	if n := reads.Load(); n != 0 {
		t.Fatalf("a classified conversation was read again: %d reads", n)
	}
}

func TestSharingALegacyConversationClassifiesItFirst(t *testing.T) {
	c := newCitationEnv(t)
	for name, entries := range map[string][]string{
		"clean":        {legacyQuestion(1), legacyReply(2, earlyAnswer)},
		"contaminated": contaminated["personal browser"],
	} {
		t.Run(name, func(t *testing.T) {
			reader := c.invite(c.owner, c.ws, name+"@example.com")
			current := c.owner.create(c.ws, nil)
			c.transcript(current, entries...)
			if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, current.ID); err != nil {
				t.Fatal(err)
			}
			member := path(c.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id))
			if name == "clean" {
				c.owner.expect(http.StatusOK, http.MethodPut, member, map[string]any{"role": "viewer"})
				return
			}
			c.refuseShare(current, reader)
			if n := c.memberCount(current); n != 0 {
				t.Fatalf("%d people were added to a legacy conversation that read a private page", n)
			}
		})
	}
}

func TestCopyingOrPublishingALegacyConversationClassifiesItFirst(t *testing.T) {
	c := newCitationEnv(t)
	dirty := c.owner.create(c.ws, nil)
	c.transcript(dirty, contaminated["personal browser"]...)
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, dirty.ID); err != nil {
		t.Fatal(err)
	}
	c.refusePublication(dirty)

	clean := c.owner.create(c.ws, nil)
	c.transcript(clean, legacyQuestion(1), legacyReply(2, earlyAnswer))
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, clean.ID); err != nil {
		t.Fatal(err)
	}
	p, err := c.svc.PublicSource(t.Context(), c.ws, c.owner.id, clean.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.PublicText(t.Context(), p); err != nil {
		t.Fatalf("publishing a clean legacy conversation: %v", err)
	}
}

func TestAHeldConversationsLiveStreamWithholdsRepliesFromTheHoldOn(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	if _, err := e.db.Exec(`UPDATE conversations SET owner_only_content = 1, reader_hold_from = 3 WHERE id = ?`, conv.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }

	reply := func(id int, text string) map[string]any {
		var entry map[string]any
		if err := json.Unmarshal([]byte(legacyReply(id, text)), &entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	live := map[string]any{"pi.live": map[string]any{"generation": map[string]any{"message": map[string]any{"role": "assistant", "content": []any{textPart(quotedPage + " streaming")}}}}}
	snapshot := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{reply(2, earlyAnswer), reply(3, quotedPage)}, "docs": live}})
	appended := line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"entries"}, 2, 0, []any{reply(4, quotedPage+" later")}}}})
	delta := line(map[string]any{"type": "ops", "ops": []any{[]any{"a", []any{"docs", "pi.live", "generation", "message", "content", 0, "text"}, quotedPage + " more"}}})
	replaced := line(map[string]any{"type": "ops", "ops": []any{[]any{"s", []any{"docs", "pi.live"}, live["pi.live"]}}})

	theirs := reader.openEvents(srv, ws, conv.ID)
	watch := e.rt.watch(t, 0)
	for i, l := range []string{snapshot, appended, delta, replaced} {
		watch.send(t, l)
		got := theirs.next().data
		if strings.Contains(got, quotedPage) {
			t.Fatalf("event %d carries a reply from the hold on: %s", i, got)
		}
		if i == 0 && !strings.Contains(got, earlyAnswer) {
			t.Fatalf("the reply before the hold was withheld: %s", got)
		}
	}
}

func TestAnEntryOfAnUnknownShapeCountsAsPrivateAndIsNeverShown(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer), `{"id":3,"kind":"pi.tool-result","model":"unexpected"}`, legacyReply(4, quotedPage))
	l.classify()
	if scan, marked, hold := l.state(); scan || !marked || hold.Int64 != 3 {
		t.Fatalf("classified = scan %v, marked %v, hold %v; want marked with the unknown entry as the hold", scan, marked, hold)
	}
	entries := l.reader.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/entries", l.current.ID)), nil).Body.String()
	if strings.Contains(entries, quotedPage) {
		t.Fatalf("the reader's entries carry a reply after an entry of an unknown shape: %s", entries)
	}
}
