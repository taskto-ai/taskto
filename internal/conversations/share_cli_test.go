package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

var ownerOnlyCLI = []string{"asks to use", "private-notes", "not allowed", "the owner said no", "work laptop", "account 2", "usage limit"}

const cliAnswer = "the cli's answer"

func cliTranscript() string {
	return strings.Join([]string{
		"? Claude Code asks to use Bash: cat /home/owner/private-notes",
		"  ✗ not allowed (the owner said no)",
		"· Claude Code (work laptop) is at its usage limit until 14:00: this turn runs on Claude Code (account 2)",
	}, "\n")
}

func cliEntry(id int) map[string]any {
	return map[string]any{"id": id, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "toolCall", "id": "c1", "name": "cli_turn", "arguments": map[string]any{"cli": "claude"}}}},
		map[string]any{"role": "toolResult", "toolCallId": "c1", "toolName": "cli_turn", "isError": false,
			"content": []any{map[string]any{"type": "text", "text": cliAnswer}},
			"details": map[string]any{"transcript": cliTranscript(), "apps": []any{map[string]any{"space": 3, "app": 4}}}},
	}}
}

func cliSlot(status string) map[string]any {
	return map[string]any{"callId": "c1", "name": "cli_turn", "status": status, "output": cliTranscript()}
}

func line(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestAViewerNeverReceivesTheOwnersCLIPermissionsOrAccountNotices(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	agent := conv.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(line(cliEntry(1)))}}

	live := map[string]any{"pi.live": map[string]any{"tools": []any{cliSlot("running")}}}
	lines := []string{
		line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{cliEntry(1)}, "docs": live}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"a", []any{"docs", "pi.live", "tools", 0, "output"}, "  ✗ not allowed (the owner said no)\n"}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"s", []any{"docs", "pi.live", "tools", 0, "output"}, cliTranscript()}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"s", []any{"docs", "pi.live", "tools", 0}, cliSlot("done")}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"s", []any{"docs", "pi.live"}, map[string]any{"tools": []any{cliSlot("done")}}}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"entries"}, 1, 0, []any{cliEntry(2)}}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"r", map[string]any{"entries": []any{cliEntry(1)}, "docs": live}}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"a", []any{"docs", "pi.live", "tools", 0, "details", "transcript"}, "  ✗ not allowed (the owner said no)\n"}}}),
		line(map[string]any{"type": "ops", "ops": []any{[]any{"s", []any{"entries", 0, "model", 1, "details", "transcript"}, cliTranscript()}}}),
	}
	plain := line(map[string]any{"type": "ops", "ops": []any{[]any{"a", []any{"docs", "pi.live", "generation", "message", "content", 0, "text"}, "visible to both"}}})

	mine := owner.openEvents(srv, ws, conv.ID)
	theirs := reader.openEvents(srv, ws, conv.ID)
	ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
	for _, l := range append(lines, plain) {
		ownerWatch.send(t, l)
		readerWatch.send(t, l)
		if got := mine.next(); got.data != l {
			t.Fatalf("the owner's stream changed %s into %s", l, got.data)
		}
		got := theirs.next()
		for _, secret := range ownerOnlyCLI {
			if strings.Contains(got.data, secret) {
				t.Fatalf("the viewer's stream carries %q: %s", secret, got.data)
			}
		}
		if l == plain && got.data != plain {
			t.Fatalf("the viewer's stream changed an event that holds nothing of the CLI: %s", got.data)
		}
		if strings.HasPrefix(l, `{"type":"value"`) && (!strings.Contains(got.data, cliAnswer) || !strings.Contains(got.data, `"callId":"c1"`)) {
			t.Fatalf("the viewer lost the answer or the tool call from the snapshot: %s", got.data)
		}
	}

	one := path(ws, fmt.Sprintf("/%d/entries", conv.ID))
	body := reader.expect(http.StatusOK, http.MethodGet, one, nil).Body.String()
	for _, secret := range ownerOnlyCLI {
		if strings.Contains(body, secret) {
			t.Fatalf("the viewer's history carries %q: %s", secret, body)
		}
	}
	if !strings.Contains(body, cliAnswer) || !strings.Contains(body, `"app":4`) {
		t.Fatalf("the viewer's history lost the answer or the saved app: %s", body)
	}
	if mine := owner.expect(http.StatusOK, http.MethodGet, one, nil).Body.String(); !strings.Contains(mine, "asks to use") || !strings.Contains(mine, "work laptop") {
		t.Fatalf("the owner's history lost its transcript: %s", mine)
	}
}

func TestAReaderNeverReceivesTheVersionsOfTheFilesATurnSaved(t *testing.T) {
	commit, version := strings.Repeat("c", 40), strings.Repeat("d", 40)
	change := func() map[string]any {
		return map[string]any{"space": 3, "path": "pin.txt", "outcome": "saved", "commit": commit, "version": version}
	}
	entry := func() map[string]any {
		e := cliEntry(1)
		e["model"].([]any)[1].(map[string]any)["details"].(map[string]any)["files"] = []any{map[string]any{"changes": []any{change()}}}
		return e
	}
	at := func(steps ...any) []any { return append([]any{"entries", 0, "model", 1, "details"}, steps...) }
	set := func(path []any, value any) string {
		return line(map[string]any{"type": "ops", "ops": []any{[]any{"s", path, value}}})
	}
	lines := map[string]string{
		"history":        line(map[string]any{"entries": []any{entry()}}),
		"snapshot":       line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{entry()}}}),
		"an entry added": line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"entries"}, 0, 0, []any{entry()}}}}),
		"details set":    set(at(), map[string]any{"files": []any{map[string]any{"changes": []any{change()}}}}),
		"files set":      set(at("files"), []any{map[string]any{"changes": []any{change()}}}),
		"a change set":   set(at("files", 0, "changes", 0), change()),
		"a version set":  set(at("files", 0, "changes", 0, "version"), version),
		"a commit set":   set(at("files", 0, "changes", 0, "commit"), commit),
	}
	for name, l := range lines {
		t.Run(name, func(t *testing.T) {
			got, err := redactForViewer([]byte(l))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(got), commit) || strings.Contains(string(got), version) {
				t.Fatalf("a reader receives a saved file's version: %s", got)
			}
			if strings.Contains(l, "pin.txt") && !strings.Contains(string(got), "pin.txt") {
				t.Fatalf("a reader lost the change itself: %s", got)
			}
			mine, err := redactForOwner([]byte(l))
			if err != nil || string(mine) != l {
				t.Fatalf("the owner's copy changed: %s, %v", mine, err)
			}
		})
	}
}

func liveSlot(name, callID string) map[string]any {
	return map[string]any{"callId": callID, "name": name, "status": "running", "output": ""}
}

func appendOutput(slot int, text string) string {
	return line(map[string]any{"type": "ops", "ops": []any{[]any{"a", []any{"docs", "pi.live", "tools", slot, "output"}, text}}})
}

func TestAViewerKeepsANonCLIToolsProgressAndLosesOnlyTheCLIs(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }

	live := map[string]any{"pi.live": map[string]any{"tools": []any{liveSlot("pause_safe", "p1"), liveSlot("cli_turn", "c1")}}}
	snapshot := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{}, "docs": live}})
	progress := appendOutput(0, "waited 200ms\n")
	secret := appendOutput(1, cliTranscript())
	removeFirst := line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"docs", "pi.live", "tools"}, 0, 1, []any{}}}})
	shifted := appendOutput(0, cliTranscript())
	unknownSlot := appendOutput(7, cliTranscript())
	added := line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"docs", "pi.live", "tools"}, 1, 0, []any{liveSlot("pause_safe", "p2")}}}})
	laterProgress := appendOutput(1, "waited 400ms\n")
	removed := line(map[string]any{"type": "ops", "ops": []any{[]any{"d", []any{"docs", "pi.live", "tools", 1}}}})
	afterRemoval := appendOutput(1, "waited 600ms\n")

	mine := owner.openEvents(srv, ws, conv.ID)
	theirs := reader.openEvents(srv, ws, conv.ID)
	ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
	sent := func(l string) (ownerGot, readerGot string) {
		t.Helper()
		ownerWatch.send(t, l)
		readerWatch.send(t, l)
		return mine.next().data, theirs.next().data
	}
	for _, l := range []string{snapshot, progress, secret, removeFirst, shifted, unknownSlot, added, laterProgress, removed, afterRemoval, snapshot, progress} {
		ownerGot, readerGot := sent(l)
		if ownerGot != l {
			t.Fatalf("the owner's stream changed %s into %s", l, ownerGot)
		}
		for _, hidden := range ownerOnlyCLI {
			if strings.Contains(readerGot, hidden) {
				t.Fatalf("the viewer's stream carries %q: %s", hidden, readerGot)
			}
		}
		switch l {
		case progress, laterProgress:
			if readerGot != l {
				t.Fatalf("the viewer lost a non-CLI tool's progress: sent %s, got %s", l, readerGot)
			}
		case secret, shifted, unknownSlot, afterRemoval:
			if !strings.Contains(readerGot, `"ops":[]`) {
				t.Fatalf("the viewer's stream kept an operation on a CLI or unknown slot: %s", readerGot)
			}
		}
	}
}

const stoppedNote = "[error] Tool cli_turn was aborted"

func stoppedCLIEntry(id int) map[string]any {
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	return map[string]any{"id": id, "kind": "pi.tool-result", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": "c1", "toolName": "cli_turn", "isError": true,
			"content": []any{text(cliTranscript()), text("<harness>\n" + stoppedNote + "\n</harness>")}},
	}, "data": map[string]any{"diagnostics": []any{map[string]any{"severity": "error", "code": "aborted", "message": "Tool cli_turn was aborted"}}}}
}

func TestAViewerNeverReceivesTheOwnersCLIPromptAfterATurnStops(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	agent := conv.agentIDForTest(t, e)
	answer := map[string]any{"id": 2, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": cliAnswer}}},
	}}
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(line(stoppedCLIEntry(1))), json.RawMessage(line(answer))}}
	e.rt.replies = map[int64][]agentrt.Message{agent: {
		{Role: "toolResult", Text: cliTranscript() + "<harness>\n" + stoppedNote + "\n</harness>"},
		{Role: "assistant", Text: cliAnswer},
	}}
	noSecrets := func(where, body string) {
		t.Helper()
		for _, secret := range ownerOnlyCLI {
			if strings.Contains(body, secret) {
				t.Fatalf("the viewer's %s carries %q: %s", where, secret, body)
			}
		}
	}

	snapshot := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{stoppedCLIEntry(1)}, "docs": map[string]any{}}})
	appended := line(map[string]any{"type": "ops", "ops": []any{[]any{"p", []any{"entries"}, 1, 0, []any{stoppedCLIEntry(2)}}}})
	theirs := reader.openEvents(srv, ws, conv.ID)
	watch := e.rt.watch(t, 0)
	for _, l := range []string{snapshot, appended} {
		watch.send(t, l)
		got := theirs.next()
		noSecrets("stream", got.data)
		if !strings.Contains(got.data, stoppedNote) {
			t.Fatalf("the viewer lost the note that the turn stopped: %s", got.data)
		}
	}

	history := reader.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/entries", conv.ID)), nil).Body.String()
	noSecrets("history", history)
	if !strings.Contains(history, stoppedNote) {
		t.Fatalf("the viewer's history lost the note that the turn stopped: %s", history)
	}
	messages := reader.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/messages", conv.ID)), nil).Body.String()
	noSecrets("messages", messages)
	if !strings.Contains(messages, cliAnswer) {
		t.Fatalf("the viewer's messages lost the answer: %s", messages)
	}
	mine := owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/messages", conv.ID)), nil).Body.String()
	if !strings.Contains(mine, "asks to use") {
		t.Fatalf("the owner's messages lost the transcript: %s", mine)
	}
}
