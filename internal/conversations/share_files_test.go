package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAReaderNeverReceivesTheNameOfAFileLeftInNoSpace(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	const secret, kept = "resignation-letter.md", "plan.md"
	loose := func() map[string]any {
		return map[string]any{"path": secret, "outcome": "refused", "code": "outside_space"}
	}
	zero := loose()
	zero["space"] = 0
	commit, version := strings.Repeat("c", 40), strings.Repeat("d", 40)
	saved := func() map[string]any {
		return map[string]any{"space": 3, "path": kept, "outcome": "saved", "commit": commit, "version": version}
	}
	files := func() []any { return []any{map[string]any{"changes": []any{loose(), saved(), zero}}} }
	entry := func(id int) map[string]any {
		en := cliEntry(id)
		en["model"].([]any)[1].(map[string]any)["details"].(map[string]any)["files"] = files()
		return en
	}
	e.rt.rawEntries = map[int64][]json.RawMessage{conv.agentIDForTest(t, e): {json.RawMessage(line(entry(1)))}}
	at := func(steps ...any) []any { return append([]any{"entries", 0, "model", 1, "details"}, steps...) }
	op := func(parts ...any) string { return line(map[string]any{"type": "ops", "ops": []any{parts}}) }
	lines := []string{
		line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{entry(1)}}}),
		op("r", map[string]any{"entries": []any{entry(1)}}),
		op("p", []any{"entries"}, 1, 0, []any{entry(2)}),
		op("s", at(), map[string]any{"files": files()}),
		op("s", at("files"), files()),
		op("s", at("files", 0), files()[0]),
		op("s", at("files", 0, "changes"), []any{loose(), saved()}),
		op("p", at("files", 0, "changes"), 0, 0, []any{loose(), saved()}),
		op("s", at("files", 0, "changes", 0), loose()),
		op("s", at("files", 0, "changes", 0, "path"), secret),
		op("a", at("files", 0, "changes", 0, "path"), secret),
	}
	mine, theirs := owner.openEvents(srv, ws, conv.ID), reader.openEvents(srv, ws, conv.ID)
	ownerWatch, readerWatch := e.rt.watch(t, 0), e.rt.watch(t, 1)
	for _, l := range lines {
		ownerWatch.send(t, l)
		readerWatch.send(t, l)
		if got := mine.next(); got.data != l {
			t.Fatalf("the owner's stream changed %s into %s", l, got.data)
		}
		got := theirs.next().data
		if strings.Contains(got, secret) {
			t.Fatalf("a reader's stream names the file: %s", got)
		}
		if strings.Contains(got, commit) || strings.Contains(got, version) {
			t.Fatalf("a reader's stream has a saved file's version: %s", got)
		}
		if strings.Count(got, kept) != strings.Count(l, kept) {
			t.Fatalf("a reader lost a saved file: %s", got)
		}
	}
	one := path(ws, fmt.Sprintf("/%d/entries", conv.ID))
	if body := reader.expect(http.StatusOK, http.MethodGet, one, nil).Body.String(); strings.Contains(body, secret) || !strings.Contains(body, kept) {
		t.Fatalf("a reader's history = %s", body)
	}
	if body := owner.expect(http.StatusOK, http.MethodGet, one, nil).Body.String(); strings.Count(body, secret) != 2 {
		t.Fatalf("the owner's history = %s", body)
	}
}
