package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	privateSaved   = "Personal/resignation-letter.md"
	privateSkipped = "Personal/salary-history.bin"
	privateLeftOut = "Personal/never-touched-by-the-agent.zip"
	privateLoose   = "loose-diagnosis.md"
)

var fileSummarySecrets = []string{privateSaved, privateSkipped, privateLeftOut, privateLoose,
	strings.Repeat("c", 40), strings.Repeat("d", 40), "too_large", "over_total", "outside_space", "secret_findings", "aws_access_key"}

func fileSummary() map[string]any {
	return map[string]any{
		"changes": []any{
			map[string]any{"space": 3, "path": privateSaved, "outcome": "saved", "commit": strings.Repeat("c", 40), "version": strings.Repeat("d", 40),
				"secret_findings": []any{map[string]any{"kind": "aws_access_key", "line": 41}}},
			map[string]any{"path": privateLoose, "outcome": "refused", "code": "outside_space"},
		},
		"skipped":  []any{map[string]any{"space": 3, "path": privateSkipped, "reason": "too_large"}},
		"left_out": []any{map[string]any{"space": 3, "path": privateLeftOut, "reason": "over_total"}},
		"more":     2,
	}
}

func olderFileSummary() map[string]any {
	return map[string]any{
		"changes":  []any{map[string]any{"space": 3, "path": privateSaved, "outcome": "saved"}},
		"skipped":  []any{map[string]any{"path": privateSkipped, "reason": "too_large"}},
		"left_out": []any{map[string]any{"path": privateLeftOut, "reason": "over_total"}},
	}
}

func entryWithFiles(id int, summary map[string]any) map[string]any {
	entry := cliEntry(id)
	entry["model"].([]any)[1].(map[string]any)["details"].(map[string]any)["files"] = []any{summary}
	return entry
}

func namesNoPrivateFile(t *testing.T, where, body string) {
	t.Helper()
	for _, secret := range append(slices.Clone(fileSummarySecrets), `"files"`) {
		if strings.Contains(body, secret) {
			t.Fatalf("%s carries %q of the owner's file summary: %s", where, secret, body)
		}
	}
}

func filesAt(steps ...any) []any {
	return append([]any{"entries", 0, "model", 1, "details"}, steps...)
}

func opsLine(ops ...any) string {
	return line(map[string]any{"type": "ops", "ops": ops})
}

func fileSummaryStream() []string {
	summary := fileSummary()
	return []string{
		line(map[string]any{"type": "value", "value": map[string]any{
			"entries": []any{entryWithFiles(1, olderFileSummary()), entryWithFiles(2, summary)},
			"docs": map[string]any{"pi.live": map[string]any{"tools": []any{
				map[string]any{"callId": "p1", "name": "pause_safe", "status": "running", "output": "", "details": map[string]any{"files": []any{summary}}},
			}}},
		}}),
		opsLine([]any{"s", filesAt("files", 0, "changes", 0, "path"), privateSaved}),
		opsLine([]any{"a", filesAt("files", 0, "changes", 0, "path"), privateSaved}),
		opsLine([]any{"t", filesAt("files", 0, "changes", 0, "path"), 1}),
		opsLine([]any{"s", filesAt("files", 0, "skipped", 0), summary["skipped"].([]any)[0]}),
		opsLine([]any{"p", filesAt("files", 0, "left_out"), 0, 0, summary["left_out"]}),
		opsLine([]any{"m", filesAt("files", 0, "left_out"), []any{1, 0}}),
		opsLine([]any{"d", filesAt("files", 0, "left_out", 1)}),
		opsLine([]any{"d", filesAt("files", 0, "skipped")}),
		opsLine([]any{"p", filesAt("files"), 1, 0, []any{summary}}),
		opsLine([]any{"s", filesAt("files", 0), summary}),
		opsLine([]any{"d", filesAt("files")}),
		opsLine([]any{"s", filesAt("files"), []any{summary}}),
		opsLine([]any{"s", filesAt(), map[string]any{"apps": []any{map[string]any{"space": 3, "app": 5}}, "files": []any{summary}}}),
		opsLine([]any{"s", filesAt("apps", 0, "app"), 6}),
		opsLine([]any{"s", filesAt()[:4], entryWithFiles(1, summary)["model"].([]any)[1]}),
		opsLine([]any{"s", filesAt()[:3], entryWithFiles(1, summary)["model"]}),
		opsLine([]any{"s", filesAt()[:2], entryWithFiles(1, summary)}),
		opsLine([]any{"p", []any{"entries"}, 2, 0, []any{entryWithFiles(3, summary)}}),
		opsLine([]any{"m", []any{"entries"}, []any{2, 0, 1}}),
		opsLine([]any{"s", filesAt("files", 0, "more"), 7}, []any{"s", filesAt("apps", 0, "app"), 8}),
		opsLine([]any{"s", []any{"docs", "pi.live", "tools", 0, "details", "files", 0, "more"}, 9}),
		opsLine([]any{"d", []any{"entries", 1}}),
		opsLine([]any{"r", map[string]any{"entries": []any{entryWithFiles(1, summary)}}}),
		opsLine([]any{"s", filesAt("files", 0, "more"), 11}),
	}
}

func replayed(t *testing.T, view any, data string) any {
	t.Helper()
	var event struct {
		Type  string  `json:"type"`
		Value any     `json:"value"`
		Ops   [][]any `json:"ops"`
	}
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		t.Fatal(err)
	}
	if event.Type == "value" {
		return event.Value
	}
	for _, op := range event.Ops {
		if op[0] == "r" {
			view = op[1]
			continue
		}
		next, err := changedAt(view, op[1].([]any), op)
		if err != nil {
			t.Fatalf("the change %v doesn't fit the reader's view: %v", op, err)
		}
		view = next
	}
	return view
}

func changedAt(node any, path, op []any) (any, error) {
	if len(path) == 0 {
		return changedList(node, op)
	}
	last := len(path) == 1 && op[0] != "p" && op[0] != "m"
	switch holder := node.(type) {
	case map[string]any:
		key, ok := path[0].(string)
		if !ok {
			return nil, fmt.Errorf("%v is not a key", path[0])
		}
		if last && op[0] == "d" {
			delete(holder, key)
			return holder, nil
		}
		child, err := changedChild(holder[key], path, op, last)
		holder[key] = child
		return holder, err
	case []any:
		at, ok := path[0].(float64)
		i := int(at)
		if !ok || i < 0 || i > len(holder) || i == len(holder) && (!last || op[0] != "s") {
			return nil, fmt.Errorf("%v is not a place in a list of %d", path[0], len(holder))
		}
		if last && op[0] == "d" {
			return slices.Delete(holder, i, i+1), nil
		}
		if i == len(holder) {
			holder = append(holder, nil)
		}
		child, err := changedChild(holder[i], path, op, last)
		holder[i] = child
		return holder, err
	}
	return nil, fmt.Errorf("nothing at %v", path)
}

func changedChild(child any, path, op []any, last bool) (any, error) {
	if !last {
		return changedAt(child, path[1:], op)
	}
	if op[0] == "s" {
		return op[2], nil
	}
	text, ok := child.(string)
	if !ok {
		return nil, fmt.Errorf("no text at %v", path)
	}
	if op[0] == "a" {
		return text + op[2].(string), nil
	}
	return text[int(op[2].(float64)):], nil
}

func changedList(node any, op []any) (any, error) {
	list, ok := node.([]any)
	if !ok {
		return nil, fmt.Errorf("no list")
	}
	if op[0] == "p" {
		at, count := int(op[2].(float64)), int(op[3].(float64))
		return slices.Replace(list, at, at+count, op[4].([]any)...), nil
	}
	order := op[2].([]any)
	if len(order) != len(list) {
		return nil, fmt.Errorf("an order of %d for a list of %d", len(order), len(list))
	}
	out := make([]any, len(list))
	for i, from := range order {
		out[i] = list[int(from.(float64))]
	}
	return out, nil
}

func TestOnlyTheOwnerReceivesTheFileSummaryOfATurn(t *testing.T) {
	for _, role := range []string{RoleViewer, RoleParticipant} {
		t.Run(role, func(t *testing.T) {
			e, srv, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": role})
			e.addTeamSpace(ws, reader.id)
			e.svc.heartbeat = time.Hour
			e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
			e.rt.rawEntries = map[int64][]json.RawMessage{conv.agentIDForTest(t, e): {
				json.RawMessage(line(entryWithFiles(1, olderFileSummary()))),
				json.RawMessage(line(entryWithFiles(2, fileSummary()))),
			}}

			one := path(ws, fmt.Sprintf("/%d/entries", conv.ID))
			history := reader.expect(http.StatusOK, http.MethodGet, one, nil).Body.String()
			namesNoPrivateFile(t, "a "+role+"'s history", history)
			if strings.Count(history, cliAnswer) != 2 || strings.Count(history, `"app":4`) != 2 {
				t.Fatalf("a %s lost an answer or a saved app: %s", role, history)
			}
			mine := owner.expect(http.StatusOK, http.MethodGet, one, nil).Body.String()
			for _, name := range []string{privateSaved, privateSkipped, privateLeftOut} {
				if strings.Count(mine, name) != 2 {
					t.Fatalf("the owner's history lost %q: %s", name, mine)
				}
			}

			owners, theirs := owner.openEvents(srv, ws, conv.ID), reader.openEvents(srv, ws, conv.ID)
			ownerWatch, feed := e.rt.watch(t, 0), &readerFeed{rt: e.rt, at: 1}
			var ownerView, readerView any
			for i, l := range fileSummaryStream() {
				ownerView = replayed(t, ownerView, l)
				ownerWatch.send(t, l)
				feed.send(t, l, ownerView, changesAStoredEntry(t, l))
				if got := owners.next().data; got != l {
					t.Fatalf("the owner's stream changed %s into %s", l, got)
				}
				got := theirs.next().data
				namesNoPrivateFile(t, fmt.Sprintf("event %d of a %s's stream", i, role), got)
				readerView = replayed(t, readerView, got)
				if want := readersCopy(t, ownerView); !reflect.DeepEqual(readerView, want) {
					t.Fatalf("after event %d a %s has\n%s\nand a new snapshot would be\n%s", i, role, line(readerView), line(want))
				}
			}
		})
	}
}

func readersCopy(t *testing.T, view any) any {
	t.Helper()
	raw, err := redactForReader([]byte(line(map[string]any{"type": "value", "value": view})), 0, onlyTeamSpace())
	if err != nil {
		t.Fatal(err)
	}
	return replayed(t, nil, string(raw))
}

func TestTheTextReadersOfAConversationHaveNoFileSummary(t *testing.T) {
	e, _, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	entry := json.RawMessage(line(entryWithFiles(1, fileSummary())))
	e.rt.rawEntries = map[int64][]json.RawMessage{conv.agentIDForTest(t, e): {entry}}

	namesNoPrivateFile(t, "a reader's messages", reader.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/messages", conv.ID)), nil).Body.String())
	text, err := e.svc.SharedTranscript(t.Context(), ws, reader.id, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	namesNoPrivateFile(t, "the text a reader's agent gets", text)
	found, err := searchableTexts(entry, 0)
	if err != nil {
		t.Fatal(err)
	}
	namesNoPrivateFile(t, "what a reader searches", strings.Join(found, "\n"))
	result := entryWithFiles(2, fileSummary())
	result["kind"], result["model"] = "pi.tool-result", result["model"].([]any)[1:]
	for _, extract := range []func(json.RawMessage) (string, error){
		func(raw json.RawMessage) (string, error) { m, err := copyMessage(raw); return m.Text, err },
		func(raw json.RawMessage) (string, error) { m, err := publicMessage(raw, owner.id); return m.Text, err },
	} {
		for _, raw := range []json.RawMessage{entry, json.RawMessage(line(result))} {
			text, err := extract(raw)
			if err != nil {
				t.Fatal(err)
			}
			namesNoPrivateFile(t, "a copy or a public page", text)
		}
	}
}
