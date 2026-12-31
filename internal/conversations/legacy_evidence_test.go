package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

func legacyCLITurn(id int, failed bool, details any) string {
	result := map[string]any{"role": "toolResult", "toolCallId": "k1", "toolName": "cli_turn", "isError": failed,
		"content": []any{textPart("done")}}
	if details != nil {
		result["details"] = details
	}
	return entryLine(map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{result}})
}

func cliSuccessEntry(id int, answer string) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": "k2", "toolName": "cli_turn", "isError": false,
			"content": []any{textPart(answer)}, "details": map[string]any{"transcript": "plain"}},
	}})
}

func otherToolEntry(id int, tool, text string) string {
	return entryLine(map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": "o1", "toolName": tool, "isError": false,
			"content": []any{textPart(text)}, "details": map[string]any{"text": text}},
	}})
}

func TestACLITurnIsHeldUnlessItsEvidenceShowsItUsedNoOwnerOnlyTool(t *testing.T) {
	long := strings.Repeat("a plain line\n", 6000)
	cases := []struct {
		name    string
		failed  bool
		details any
		held    bool
	}{
		{"older turn whose transcript names no such tool", false, map[string]any{"transcript": "· Claude Code used Bash"}, false},
		{"older turn whose transcript names a file read", false, map[string]any{"transcript": "· Claude Code used mcp__taskto__read_file"}, true},
		{"older failed turn with a clean transcript", true, map[string]any{"transcript": "· Claude Code used Bash"}, true},
		{"older turn with a transcript cut at its limit", false, map[string]any{"transcript": long}, true},
		{"older turn with no transcript", false, map[string]any{"help": map[string]any{}}, true},
		{"turn with no details", false, nil, true},
		{"turn whose details are not an object", false, "unreadable", true},
		{"structured list without an owner-only tool", false, map[string]any{"tools": []string{"Bash", "mcp__taskto__list_cards"}}, false},
		{"structured list with a file read", false, map[string]any{"tools": []string{"mcp__taskto__read_file"}}, true},
		{"structured list with a browser tool", false, map[string]any{"tools": []string{"taskto__browser_snapshot"}}, true},
		{"structured list that says it is partial", false, map[string]any{"tools": []string{"Bash"}, "toolsPartial": true}, true},
		{"failed turn with a structured list that shows none", true, map[string]any{"tools": []string{"Bash"}}, false},
		{"turn with a structured empty list", false, map[string]any{"tools": []string{}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer), legacyCLITurn(3, c.failed, c.details), legacyReply(4, quotedPage))
			l.classify()
			scan, marked, hold := l.state()
			if scan || marked != c.held || hold.Valid != c.held {
				t.Fatalf("classified = scan %v, marked %v, hold %v; want held %v", scan, marked, hold, c.held)
			}
		})
	}
}

func TestAPersonalBrowserResultIsNotExemptedByAnotherTurnsTestingCall(t *testing.T) {
	cases := map[string][]string{
		"the same call id used by the testing browser in an earlier turn": {
			legacyQuestion(1), browserCall(2, "c1", map[string]any{"browser": "testing"}), resultEntry(3, "c1", "browser_snapshot"), legacyReply(4, earlyAnswer),
			legacyQuestion(5), browserCall(6, "c1", map[string]any{"browser": "personal"}), resultEntry(7, "c1", "browser_snapshot"), legacyReply(8, quotedPage),
		},
		"two calls with one id in a turn, one of them personal": {
			legacyQuestion(1), browserCall(2, "c1", map[string]any{"browser": "testing"}), browserCall(3, "c1", map[string]any{"browser": "personal"}),
			resultEntry(4, "c1", "browser_snapshot"), legacyReply(5, quotedPage),
		},
		"a result that answers a call of another tool": {
			legacyQuestion(1), entryLine(map[string]any{"id": 2, "kind": "pi.assistant", "model": []any{
				map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []any{map[string]any{"type": "toolCall", "id": "c1", "name": "list_cards", "arguments": map[string]any{"browser": "testing"}}}},
			}}), resultEntry(3, "c1", "browser_snapshot"), legacyReply(4, quotedPage),
		},
		"a second result for one testing call": {
			legacyQuestion(1), browserCall(2, "c1", map[string]any{"browser": "testing"}), resultEntry(3, "c1", "browser_snapshot"), resultEntry(4, "c1", "browser_snapshot"), legacyReply(5, quotedPage),
		},
		"a testing call of an earlier turn answered after the next question": {
			legacyQuestion(1), browserCall(2, "c1", map[string]any{"browser": "testing"}), legacyQuestion(3), resultEntry(4, "c1", "browser_snapshot"), legacyReply(5, quotedPage),
		},
	}
	want := map[string]int64{
		"the same call id used by the testing browser in an earlier turn":    7,
		"two calls with one id in a turn, one of them personal":              4,
		"a result that answers a call of another tool":                       3,
		"a second result for one testing call":                               4,
		"a testing call of an earlier turn answered after the next question": 4,
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			l := newLegacyEnv(t, entries...)
			l.classify()
			scan, marked, hold := l.state()
			if scan || !marked || hold.Int64 != want[name] {
				t.Fatalf("classified = scan %v, marked %v, hold %v; want held from entry %d", scan, marked, hold, want[name])
			}
		})
	}
}

func TestATestingCallStillMatchesItsResultAcrossPages(t *testing.T) {
	entries := []string{legacyQuestion(1), browserCall(2, "c1", map[string]any{"browser": "testing"})}
	for i := 3; i < 3+maxPageEntries+20; i++ {
		entries = append(entries, entryLine(map[string]any{"id": i, "kind": "taskto.note", "data": map[string]any{"text": "n"}, "model": []any{}}))
	}
	last := 3 + maxPageEntries + 20
	entries = append(entries, resultEntry(last, "c1", "browser_snapshot"), legacyReply(last+1, "the test page loaded"))
	l := newLegacyEnv(t, entries...)
	l.classify()
	if scan, marked, hold := l.state(); scan || marked || hold.Valid {
		t.Fatalf("a testing call and its result on different pages = scan %v, marked %v, hold %v; want clean", scan, marked, hold)
	}
}

func TestACopyMadeBeforeTheUpgradeIsHeldFromItsFirstEntry(t *testing.T) {
	copied := entryLine(map[string]any{"id": 3, "kind": "taskto.copy", "model": []any{
		map[string]any{"role": "assistant", "content": []any{textPart(quotedPage)}},
	}})
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer), copied, legacyReply(4, quotedPage))
	l.exec(`UPDATE conversations SET unchecked_copy = 1 WHERE id = ?`, l.current.ID)
	l.classify()
	scan, marked, hold := l.state()
	if scan || !marked || hold.Int64 != 3 {
		t.Fatalf("classified = scan %v, marked %v, hold %v; want marked from the copied entry", scan, marked, hold)
	}
	l.eachView(func(where, body string) {
		if strings.Contains(body, quotedPage) {
			t.Fatalf("the reader's %s carries a copied reply: %s", where, body)
		}
	})
}

func TestARecordedPrivateAttachmentIsWhereTheHoldStarts(t *testing.T) {
	const embedded = "a linked conversation's private transcript"
	for name, data := range map[string]map[string]any{
		"linked conversation": {"v": 1, "author": 1, "text": "typed", "attached": []any{map[string]any{"conversation": 9, "title": "t", "text": embedded}}},
		"attached file":       {"v": 1, "author": 1, "files": []any{map[string]any{"space": 1, "path": "a.md"}}},
		"private input":       {"v": 1, "author": 1, "private": true},
		"cited document":      {"v": 1, "author": 1, "cited": true},
	} {
		t.Run(name, func(t *testing.T) {
			input := entryLine(map[string]any{"id": 3, "kind": "taskto.input", "data": data, "model": []any{
				map[string]any{"role": "user", "content": "typed\n\n---\nContext: " + embedded},
			}})
			l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer), input, legacyReply(4, quotedPage))
			l.classify()
			if scan, marked, hold := l.state(); scan || !marked || hold.Int64 != 3 {
				t.Fatalf("classified = scan %v, marked %v, hold %v; want marked from the input", scan, marked, hold)
			}
			entries := l.reader.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/entries", l.current.ID)), nil).Body.String()
			if strings.Contains(entries, quotedPage) || name != "cited document" && strings.Contains(entries, embedded) {
				t.Fatalf("the reader's entries carry the attachment or the reply after it: %s", entries)
			}
		})
	}
}

func TestAReaderGetsTheTypedTextOfAnInputNotItsExpandedContent(t *testing.T) {
	const embedded = "a linked conversation's private transcript"
	input := `{"id":1,"kind":"taskto.input","data":{"v":1,"author":1,"text":"typed words","attached":[{"conversation":9,"title":"t","text":"` + embedded + `"}]},` +
		`"model":[{"role":"user","content":"typed words\n\n---\nContext: ` + embedded + `"}]}`
	read, err := redactForReader([]byte(input), 0, readerSpaces{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(read), embedded) || !strings.Contains(string(read), "typed words") {
		t.Fatalf("a reader's input = %s, want the typed words and no linked text", read)
	}
	own, err := redactForOwner([]byte(input))
	if err != nil || !strings.Contains(string(own), embedded) {
		t.Fatalf("the owner's input = %s, %v, want it whole", own, err)
	}
}

func toolResultJSON(id int, tool, text string) []byte {
	return []byte(otherToolEntry(id, tool, text))
}

func TestFromTheHoldOnEveryToolResultIsWithheldFromAReader(t *testing.T) {
	for _, tool := range []string{"cli_turn", "app_catalog", "app_guide", "list_app_templates"} {
		t.Run(tool, func(t *testing.T) {
			held, err := redactForReader(toolResultJSON(5, tool, quotedPage), 5, readerSpaces{})
			if err != nil || strings.Contains(string(held), quotedPage) || !strings.Contains(string(held), `"toolResult"`) {
				t.Fatalf("a result at the hold = %s, %v, want its role kept and no text", held, err)
			}
			before, err := redactForReader(toolResultJSON(4, tool, quotedPage), 5, readerSpaces{})
			if err != nil || !strings.Contains(string(before), quotedPage) {
				t.Fatalf("a result before the hold = %s, %v, want it kept", before, err)
			}
			free, err := redactForReader(toolResultJSON(9, tool, quotedPage), 0, readerSpaces{})
			if err != nil || !strings.Contains(string(free), quotedPage) {
				t.Fatalf("a result with no hold = %s, %v, want it kept", free, err)
			}
		})
	}
}

func TestACLIResultAfterTheHoldNeverReachesAReaderThroughAnyView(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer), resultEntry(3, "f1", "read_file"),
		cliSuccessEntry(4, "the CLI answered: "+quotedPage), otherToolEntry(5, "list_cards", quotedPage), legacyReply(6, "fine"))
	l.classify()
	l.eachView(func(where, body string) {
		if strings.Contains(body, quotedPage) {
			t.Fatalf("the reader's %s carries a tool result after the hold: %s", where, body)
		}
	})
}

func TestAHeldReadersLiveToolOutputAndLaterEntryEditsAreWithheld(t *testing.T) {
	snapshot := `{"type":"value","value":{"entries":[],"docs":{"pi.live":{"tools":[{"callId":"c1","name":"pause_safe","output":"` + quotedPage + `"}]}}}}`
	update := `{"type":"ops","ops":[["s",["docs","pi.live","tools",0,"output"],"` + quotedPage + ` more"]]}`
	edit := `{"type":"ops","ops":[["a",["entries",3,"model",0,"content",0,"text"],"` + quotedPage + `"]]}`
	events := []string{snapshot, update, edit}

	held := &viewerFilter{hold: 3}
	for i, event := range events {
		got, err := held.redact([]byte(event))
		if err != nil && !errors.Is(err, errFreshSnapshot) || strings.Contains(string(got), quotedPage) {
			t.Fatalf("event %d for a reader with a hold = %s, %v, want no text", i, got, err)
		}
	}

	free := &viewerFilter{}
	for i, event := range events[:2] {
		got, err := free.redact([]byte(event))
		if err != nil || !strings.Contains(string(got), quotedPage) {
			t.Fatalf("event %d for a reader with no hold = %s, %v, want the other tool's output kept", i, got, err)
		}
	}
}

func TestAnUnclassifiedConversationStaysPendingWhileItsRuntimeIsBusy(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer))
	agent := l.current.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.busy = map[int64]bool{agent: true}
	l.rt.mu.Unlock()
	l.classify()
	if scan, marked, _ := l.state(); !scan || marked {
		t.Fatalf("a busy conversation = scan %v, marked %v; want it still pending", scan, marked)
	}
	messages, _, _, _ := l.readerSees()
	if strings.Contains(messages, earlyAnswer) {
		t.Fatalf("the reader sees a reply of a conversation still pending: %s", messages)
	}
	l.rt.mu.Lock()
	l.rt.busy[agent] = false
	l.rt.mu.Unlock()
	l.classify()
	if scan, marked, _ := l.state(); scan || marked {
		t.Fatalf("an idle clean conversation = scan %v, marked %v; want classified clean", scan, marked)
	}
}

func TestAConversationThatGrewWhileItWasScannedStaysPending(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer))
	agent := l.current.agentIDForTest(t, l.env)
	var reads atomic.Int64
	l.rt.setOnRead(func(op string) {
		if op != "entries" {
			return
		}
		grown := map[int64]string{2: legacyReply(3, earlyAnswer), 4: resultEntry(4, "f1", "read_file")}[reads.Add(1)]
		if grown == "" {
			return
		}
		l.rt.mu.Lock()
		defer l.rt.mu.Unlock()
		l.rt.rawEntries[agent] = append(l.rt.rawEntries[agent], json.RawMessage(grown))
	})
	l.classify()
	if scan, marked, _ := l.state(); !scan || marked {
		t.Fatalf("a history that grew during the scan = scan %v, marked %v; want it still pending", scan, marked)
	}
	l.classify()
	if scan, marked, hold := l.state(); scan || !marked || hold.Int64 != 4 {
		t.Fatalf("the next scan = scan %v, marked %v, hold %v; want the new file result found", scan, marked, hold)
	}
}

func TestAnAffectedScanMarksTheConversationEvenWhileItsRuntimeIsBusy(t *testing.T) {
	l := newLegacyEnv(t, contaminated["file source"]...)
	agent := l.current.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.busy = map[int64]bool{agent: true}
	l.rt.mu.Unlock()
	l.classify()
	if scan, marked, hold := l.state(); scan || !marked || hold.Int64 != 3 {
		t.Fatalf("an affected busy conversation = scan %v, marked %v, hold %v; want marked from the result", scan, marked, hold)
	}
}

func TestTheShareAvailabilityReadWritesNothingAndStaysCautiousWhileBusy(t *testing.T) {
	c := newCitationEnv(t)
	endpoint := func(conv Conversation) string { return path(c.ws, fmt.Sprintf("/%d/share-availability", conv.ID)) }
	state := func(conv Conversation) (scan, marked bool) {
		if err := c.db.QueryRow(`SELECT owner_only_scan, owner_only_content FROM conversations WHERE id = ?`, conv.ID).Scan(&scan, &marked); err != nil {
			t.Fatal(err)
		}
		return scan, marked
	}
	legacy := func(entries ...string) Conversation {
		conv := c.owner.create(c.ws, nil)
		c.transcript(conv, entries...)
		if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, conv.ID); err != nil {
			t.Fatal(err)
		}
		return conv
	}
	dirty, clean, busy := legacy(contaminated["personal browser"]...), legacy(legacyQuestion(1), legacyReply(2, earlyAnswer)), legacy(legacyQuestion(1))
	c.rt.mu.Lock()
	c.rt.busy = map[int64]bool{busy.agentIDForTest(t, c.env): true}
	c.rt.mu.Unlock()
	for _, c2 := range []struct {
		conv Conversation
		want bool
	}{{dirty, true}, {clean, false}, {busy, true}} {
		conv, want := c2.conv, c2.want
		got := decode[ShareAvailability](t, c.owner.expect(http.StatusOK, http.MethodGet, endpoint(conv), nil))
		if got.PrivateAttachments != want {
			t.Fatalf("conversation %d: private_attachments = %v, want %v", conv.ID, got.PrivateAttachments, want)
		}
		if scan, marked := state(conv); !scan || marked {
			t.Fatalf("conversation %d after a read: scan %v, marked %v; a GET must write nothing", conv.ID, scan, marked)
		}
	}
}

func gateFreeDuring(rt *fakeRuntime, svc *Service, conversation int64) *atomic.Bool {
	var free atomic.Bool
	rt.setOnRead(func(op string) {
		var pending bool
		if op != "entries" || svc.db.QueryRow(`SELECT owner_only_scan = 1 FROM conversations WHERE id = ?`, conversation).Scan(&pending) != nil || !pending {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		if release, err := svc.gate.Use(ctx, conversation); err == nil {
			release()
			free.Store(true)
		}
	})
	return &free
}

func TestCopyingALegacyConversationClassifiesItUnderTheGate(t *testing.T) {
	for name, entries := range map[string][]string{
		"clean":        {legacyQuestion(1), legacyReply(2, earlyAnswer)},
		"contaminated": contaminated["personal browser"],
	} {
		t.Run(name, func(t *testing.T) {
			l := newLegacyEnv(t, entries...)
			l.svc.SetContinueModels(func(context.Context, Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
				return l.runnable[1:], nil
			})
			free := gateFreeDuring(l.rt, l.svc, l.current.ID)
			url := path(l.ws, fmt.Sprintf("/%d/copy", l.current.ID))
			if name == "contaminated" {
				l.reader.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPost, url, struct{}{})
			} else {
				l.reader.expect(http.StatusCreated, http.MethodPost, url, struct{}{})
			}
			if free.Load() {
				t.Fatal("the conversation's gate was free while a copy classified it")
			}
			if scan, _, _ := l.state(); scan {
				t.Fatal("the copy left the conversation unclassified")
			}
		})
	}
}

func TestPublishingALegacyConversationClassifiesItUnderTheGate(t *testing.T) {
	c := newCitationEnv(t)
	conv := c.owner.create(c.ws, nil)
	c.transcript(conv, legacyQuestion(1), legacyReply(2, earlyAnswer))
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, conv.ID); err != nil {
		t.Fatal(err)
	}
	free := gateFreeDuring(c.rt, c.svc, conv.ID)
	p, err := c.svc.PublicSource(t.Context(), c.ws, c.owner.id, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.PublicText(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if free.Load() {
		t.Fatal("the conversation's gate was free while publishing classified it")
	}
	agent := conv.agentIDForTest(t, c.env)
	c.rt.mu.Lock()
	c.rt.busy = map[int64]bool{agent: true}
	c.rt.mu.Unlock()
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, conv.ID); err != nil {
		t.Fatal(err)
	}
	_, err = c.svc.PublicText(t.Context(), p)
	var refused *apierr.Error
	if err == nil || !errors.As(err, &refused) || refused.Status != http.StatusConflict || refused.Code != apierr.CodeConversationBusy {
		t.Fatalf("publishing a conversation whose runtime is busy and unclassified = %v, want 409 conversation_busy", err)
	}
}
