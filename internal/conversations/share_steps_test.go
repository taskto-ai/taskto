package conversations

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	teamSpace = 3
	later     = 4102444800000
)

func onlyTeamSpace() readerSpaces {
	return readerSpaces{workspace: 1, among: func(ids []int64) (map[int64]readerSpace, error) {
		found := map[int64]readerSpace{}
		if slices.Contains(ids, teamSpace) {
			found[teamSpace] = readerSpace{generation: 1}
		}
		return found, nil
	}}
}

func (e *env) addTeamSpace(ws int64, readers ...int64) {
	e.t.Helper()
	if _, err := e.db.Exec("INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team')", teamSpace, ws); err != nil {
		e.t.Fatal(err)
	}
	for _, reader := range readers {
		e.joinsTeamSpace(reader)
	}
}

func (e *env) joinsTeamSpace(user int64) {
	e.t.Helper()
	if _, err := e.db.Exec("INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')", teamSpace, user); err != nil {
		e.t.Fatal(err)
	}
}

type readerFeed struct {
	rt *fakeRuntime
	at int
}

func (f *readerFeed) send(t *testing.T, l string, ownerView any, again bool) {
	t.Helper()
	f.rt.watch(t, f.at).send(t, l)
	if !again {
		return
	}
	f.at++
	f.rt.watch(t, f.at).send(t, line(map[string]any{"type": "value", "value": ownerView}))
}

func changesAStoredEntry(t *testing.T, l string) bool {
	t.Helper()
	var event struct {
		Ops [][]any `json:"ops"`
	}
	if err := json.Unmarshal([]byte(l), &event); err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(event.Ops, func(op []any) bool {
		path, _ := op[1].([]any)
		if len(path) == 0 || path[0] != "entries" || slices.Contains(path, any("files")) || slices.Contains(path, any("transcript")) {
			return false
		}
		return len(path) > 1 || op[0] == "m"
	})
}

const (
	ownersSpace  = 1
	foreignSpace = 9
	hush         = "hush-resignation"
	teamText     = "team-roadmap"
)

func stepCallPart(id, name string, args map[string]any) map[string]any {
	return map[string]any{"type": "toolCall", "id": id, "name": name, "arguments": args}
}

func asks(entry int, content ...any) map[string]any {
	return map[string]any{"id": entry, "kind": "pi.assistant", "model": []any{map[string]any{"role": "assistant", "timestamp": later, "content": content}}}
}

func answers(entry int, id, name, text string) map[string]any {
	return map[string]any{"id": entry, "kind": "pi.tool-result", "data": map[string]any{"diagnostics": []any{}}, "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": id, "toolName": name, "isError": false, "timestamp": later,
			"content": []any{textPart(text)}, "details": map[string]any{"said": text}},
	}}
}

func inSpace(space any, name string) map[string]any {
	return map[string]any{"space_id": space, "path": name + ".md"}
}

func saidIn(space int, name string) string { return line(inSpace(space, name)) }

func readerSnapshot(t *testing.T, entries ...any) map[string]any {
	t.Helper()
	return readersCopy(t, map[string]any{"entries": entries}).(map[string]any)
}

func TestAStepShowsToAReaderOnlyWhenEverySpaceItNamesIsShared(t *testing.T) {
	broken := stepCallPart("c1", "read_doc", inSpace(teamSpace, hush))
	broken["argumentsError"] = hush
	cases := []struct {
		name string
		call map[string]any
		said string
		want bool
	}{
		{"a shared space", stepCallPart("c1", "read_doc", inSpace(teamSpace, teamText)), saidIn(teamSpace, teamText), true},
		{"a tool that touches no space", stepCallPart("c1", "app_guide", map[string]any{"topic": teamText}), teamText, true},
		{"the owner's space", stepCallPart("c1", "write_doc", inSpace(ownersSpace, hush)), saidIn(ownersSpace, hush), false},
		{"another workspace's space", stepCallPart("c1", "read_doc", inSpace(foreignSpace, hush)), saidIn(foreignSpace, hush), false},
		{"a space that doesn't exist", stepCallPart("c1", "read_doc", inSpace(999, hush)), saidIn(999, hush), false},
		{"no space", stepCallPart("c1", "search_docs", map[string]any{"query": hush}), saidIn(teamSpace, hush), false},
		{"a space that is no number", stepCallPart("c1", "read_doc", inSpace("3", hush)), saidIn(teamSpace, hush), false},
		{"arguments that failed", broken, saidIn(teamSpace, hush), false},
		{"a tool with no rule", stepCallPart("c1", "future_tool", inSpace(teamSpace, hush)), saidIn(teamSpace, hush), false},
		{"a tool that is never shown", stepCallPart("c1", "list_app_effects", inSpace(teamSpace, hush)), saidIn(teamSpace, hush), false},
		{"a copy into the owner's space", stepCallPart("c1", "duplicate_app", map[string]any{"space_id": teamSpace, "app_id": 4, "name": hush, "destination_space_id": ownersSpace}), saidIn(teamSpace, hush), false},
		{"an app that writes to the owner's space", stepCallPart("c1", "create_app", map[string]any{"space_id": teamSpace, "definition": map[string]any{
			"actions": []any{map[string]any{"effects": []any{map[string]any{"space_id": ownersSpace, "path": hush}}}}}}), saidIn(teamSpace, hush), false},
		{"a second key the server would read", stepCallPart("c1", "read_doc", map[string]any{"space_id": teamSpace, "Space_ID": ownersSpace, "path": hush}), saidIn(teamSpace, hush), false},
		{"another case of a destination", stepCallPart("c1", "duplicate_app", map[string]any{"space_id": teamSpace, "Destination_Space_ID": ownersSpace, "name": hush}), saidIn(teamSpace, hush), false},
		{"a destination that folds to the same", stepCallPart("c1", "duplicate_app", map[string]any{"space_id": teamSpace, "destination_\u017fpace_id": ownersSpace, "name": hush}), saidIn(teamSpace, hush), false},
		{"a key that folds to the same", stepCallPart("c1", "read_doc", map[string]any{"space_id": teamSpace, "\u017fpace_id": ownersSpace, "path": hush}), saidIn(teamSpace, hush), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name := c.call["name"].(string)
			got := line(readerSnapshot(t, asks(1, c.call), answers(2, "c1", name, c.said)))
			if strings.Contains(got, hush) {
				t.Fatalf("a reader receives the private step: %s", got)
			}
			if shown := strings.Count(got, `"`+name+`"`) == 2 && strings.Contains(got, teamText); shown != c.want {
				t.Fatalf("shown = %v, want %v: %s", shown, c.want, got)
			}
			if withheld := strings.Count(got, `"private_step"`) == 2; withheld == c.want {
				t.Fatalf("withheld = %v, want %v: %s", withheld, !c.want, got)
			}
		})
	}
}

func TestAShownStepsResultIsWithheldUnlessItIsKnownToBeOfSharedSpaces(t *testing.T) {
	failed := answers(2, "c1", "list_boards", saidIn(teamSpace, hush))
	failed["model"].([]any)[0].(map[string]any)["isError"] = true
	cases := map[string]map[string]any{
		"names the owner's space": answers(2, "c1", "list_boards", line([]any{inSpace(teamSpace, "a"), inSpace(ownersSpace, hush)})),
		"is not JSON":             answers(2, "c1", "list_boards", hush),
		"is cut short":            answers(2, "c1", "list_boards", saidIn(teamSpace, hush)[:30]),
		"has more after it":       answers(2, "c1", "list_boards", saidIn(teamSpace, "a")+" "+hush),
		"failed":                  failed,
	}
	for name, result := range cases {
		t.Run(name, func(t *testing.T) {
			got := line(readerSnapshot(t, asks(1, stepCallPart("c1", "list_boards", inSpace(teamSpace, teamText))), result))
			if strings.Contains(got, hush) || !strings.Contains(got, teamText) || strings.Count(got, `"list_boards"`) != 2 {
				t.Fatalf("want the call kept and its result withheld: %s", got)
			}
		})
	}
}

func TestAResultWhoseCallIsNotThereIsWithheld(t *testing.T) {
	got := line(readerSnapshot(t, answers(2, hush, "read_doc", saidIn(teamSpace, hush))))
	if strings.Contains(got, hush) || strings.Contains(got, "read_doc") {
		t.Fatalf("a reader receives a result with no call: %s", got)
	}
}

func TestTwoCallsWithOneIdAreBothPrivateWhenOneIs(t *testing.T) {
	got := line(readerSnapshot(t, asks(1, stepCallPart("c1", "read_doc", inSpace(ownersSpace, hush)), stepCallPart("c1", "read_doc", inSpace(teamSpace, teamText))),
		answers(2, "c1", "read_doc", saidIn(teamSpace, hush))))
	if strings.Contains(got, hush) {
		t.Fatalf("a private call's result shows through a shared call of the same id: %s", got)
	}
}

func TestAWithheldStepsIdCarriesNothingAndStillJoinsItsResult(t *testing.T) {
	id := "write_doc_" + hush
	view := readerSnapshot(t, asks(7, textPart("a"), stepCallPart(id, "write_doc", inSpace(ownersSpace, hush))), answers(8, id, "write_doc", saidIn(ownersSpace, hush)))
	entries := view["entries"].([]any)
	message := func(i int) map[string]any { return entries[i].(map[string]any)["model"].([]any)[0].(map[string]any) }
	want := map[string]any{"type": "toolCall", "id": "step-7-0-1", "name": "private_step", "arguments": map[string]any{}}
	if got := message(0)["content"].([]any)[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("the call = %v, want %v", got, want)
	}
	result := map[string]any{"role": "toolResult", "toolCallId": "step-7-0-1", "toolName": "private_step", "content": []any{}, "isError": false, "timestamp": float64(later)}
	if got := message(1); !reflect.DeepEqual(got, result) {
		t.Fatalf("the result = %v, want %v", got, result)
	}
	if _, kept := entries[1].(map[string]any)["data"]; kept {
		t.Fatalf("the result's entry keeps its data: %v", entries[1])
	}
}

func TestACLITurnTellsAReaderOnlyWhatItDidInSharedSpaces(t *testing.T) {
	turn := func(details map[string]any) map[string]any {
		entry := answers(2, "c1", "cli_turn", "done")
		entry["model"].([]any)[0].(map[string]any)["details"] = details
		return entry
	}
	ask := asks(1, stepCallPart("c1", "cli_turn", map[string]any{"cli": "claude"}))
	change := func(space any, name string) map[string]any {
		return map[string]any{"tool": "write_doc", "space": space, "path": name}
	}
	detailsOf := func(details map[string]any) any {
		view := readerSnapshot(t, ask, turn(details))
		return view["entries"].([]any)[1].(map[string]any)["model"].([]any)[0].(map[string]any)["details"]
	}
	mixed := detailsOf(map[string]any{
		"changes": []any{change(teamSpace, teamText), change(ownersSpace, hush), change(foreignSpace, hush), map[string]any{"tool": "write_doc", "path": hush}},
		"apps":    []any{map[string]any{"space": ownersSpace, "app": 8}, map[string]any{"space": teamSpace, "app": 4}},
	})
	want := map[string]any{"private": true, "changes": []any{map[string]any{"tool": "write_doc", "space": 3.0, "path": teamText}}, "apps": []any{map[string]any{"space": 3.0, "app": 4.0}}}
	if !reflect.DeepEqual(mixed, want) {
		t.Fatalf("a mixed turn = %v, want %v", mixed, want)
	}
	if got := detailsOf(map[string]any{"changes": []any{change(ownersSpace, hush)}}); !reflect.DeepEqual(got, map[string]any{"private": true}) {
		t.Fatalf("a private turn = %v, want only that something was private", got)
	}
	if got := line(detailsOf(map[string]any{"changes": []any{change(teamSpace, teamText)}})); strings.Contains(got, "private") || !strings.Contains(got, teamText) {
		t.Fatalf("a turn in shared spaces = %s, want it whole", got)
	}
}

func TestASpaceThatCannotBeLookedUpGivesAReaderNothing(t *testing.T) {
	down := errors.New("the database is away")
	event := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, hush)))}}})
	got, err := redactForReader([]byte(event), 0, readerSpaces{among: func([]int64) (map[int64]readerSpace, error) { return nil, down }})
	if !errors.Is(err, down) || got != nil {
		t.Fatalf("got %s, %v; want nothing and the error", got, err)
	}
}

func TestEveryAgentToolHasAStepRule(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "agenttools", "tools.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tools []struct {
		Name   string          `json:"name"`
		Schema json.RawMessage `json:"input_schema"`
	}
	if err := json.Unmarshal(raw, &tools); err != nil || len(tools) == 0 {
		t.Fatalf("%d tools, %v", len(tools), err)
	}
	named := map[string]bool{cliTool: true, "pause_safe": true, "pause_once": true}
	for _, tool := range tools {
		named[tool.Name] = true
		rule, decided := stepRules[tool.Name]
		if !decided {
			t.Errorf("%s has no rule in step_rules.go: say whether a reader of a shared conversation may see it", tool.Name)
		}
		if len(tool.Schema) == 0 {
			t.Errorf("%s has no input schema to check", tool.Name)
		}
		if rule == stepOpen && strings.Contains(string(tool.Schema), "space_id") {
			t.Errorf("%s takes a space and shows to every reader", tool.Name)
		}
	}
	for name := range stepRules {
		if !named[name] {
			t.Errorf("%s has a rule and is no tool", name)
		}
	}
}

type streamStep struct {
	name  string
	ops   []any
	again bool
	shows string
}

func liveAt(steps ...any) []any { return append([]any{"docs", "pi.live"}, steps...) }

func contentAt(steps ...any) []any {
	return liveAt(append([]any{"generation", "message", "content"}, steps...)...)
}

func stepSlot(id, name, output string) map[string]any {
	return map[string]any{"callId": id, "name": name, "status": "running", "output": output, "details": map[string]any{"said": output}}
}

func stepStream() []streamStep {
	private := stepCallPart("write_doc_"+hush, "write_doc", inSpace(ownersSpace, hush))
	team := stepCallPart("t1", "read_doc", inSpace(teamSpace, teamText))
	streaming := map[string]any{"message": map[string]any{"role": "assistant", "content": []any{textPart("so")}}}
	return []streamStep{
		{name: "a reply starts", ops: []any{[]any{"s", liveAt("generation"), streaming}}},
		{name: "a call streams", ops: []any{[]any{"p", contentAt(), 1, 0, []any{stepCallPart("write_doc_"+hush, "write_doc", map[string]any{})}}}, shows: "pending_step"},
		{name: "its path streams", ops: []any{[]any{"s", contentAt(1, "arguments", "path"), hush}}},
		{name: "its path grows", ops: []any{[]any{"a", contentAt(1, "arguments", "path"), hush}}},
		{name: "its arguments are replaced", ops: []any{[]any{"s", contentAt(1, "arguments"), inSpace(ownersSpace, hush)}}},
		{name: "a shared call streams", ops: []any{[]any{"s", contentAt(2), team}}},
		{name: "the text grows", ops: []any{[]any{"a", contentAt(0, "text"), " visible"}}, shows: " visible"},
		{name: "the content is replaced", ops: []any{[]any{"s", contentAt(), []any{textPart("so"), private}}}},
		{name: "the message is replaced", ops: []any{[]any{"s", liveAt("generation", "message"), map[string]any{"role": "assistant", "content": []any{private}}}}},
		{name: "the calls are stored and start", ops: []any{
			[]any{"d", liveAt("generation")},
			[]any{"s", liveAt("tools"), []any{stepSlot("write_doc_"+hush, "write_doc", ""), stepSlot("t1", "read_doc", ""), stepSlot("g1", "app_guide", ""), stepSlot("w1", "pause_safe", "")}},
			[]any{"p", []any{"entries"}, 2, 0, []any{asks(3, textPart("both"), private, team, stepCallPart("g1", "app_guide", map[string]any{}), stepCallPart("w1", "pause_safe", map[string]any{}))}},
		}, shows: teamText},
		{name: "a private slot speaks", ops: []any{[]any{"s", liveAt("tools", 0, "output"), hush}}},
		{name: "a private slot says more", ops: []any{[]any{"a", liveAt("tools", 0, "output"), hush}}},
		{name: "a private slot has details", ops: []any{[]any{"s", liveAt("tools", 0, "details"), map[string]any{"path": hush}}}},
		{name: "a shared slot speaks before it is checked", ops: []any{[]any{"s", liveAt("tools", 1, "output"), hush}}},
		{name: "an open slot speaks before it is checked", ops: []any{[]any{"s", liveAt("tools", 2, "output"), hush}}},
		{name: "a pause speaks", ops: []any{[]any{"s", liveAt("tools", 3, "output"), "waited"}}, shows: "waited"},
		{name: "a private slot ends", ops: []any{[]any{"s", liveAt("tools", 0, "status"), "done"}}, shows: `"done"`},
		{name: "nested tools", ops: []any{[]any{"s", liveAt("nestedTools"), []any{map[string]any{"arguments": hush}}}}},
		{name: "the slots shift", ops: []any{[]any{"p", liveAt("tools"), 0, 1, []any{}}}},
		{name: "a slot is replaced", ops: []any{[]any{"s", liveAt("tools", 0), stepSlot("write_doc_"+hush, "write_doc", hush)}}},
		{name: "the results are stored", ops: []any{
			[]any{"d", liveAt("tools")},
			[]any{"p", []any{"entries"}, 3, 0, []any{answers(4, "write_doc_"+hush, "write_doc", saidIn(ownersSpace, hush)), answers(5, "t1", "read_doc", saidIn(teamSpace, "team-answer"))}},
		}, shows: "team-answer"},
		{name: "a clean trim", ops: []any{[]any{"p", []any{"entries"}, 0, 2, []any{}}, []any{"s", []any{"before"}, 3}}},
		{name: "a trim between a call and its result", ops: []any{[]any{"p", []any{"entries"}, 0, 1, []any{}}, []any{"s", []any{"before"}, 4}}, again: true},
		{name: "a later call", ops: []any{[]any{"p", []any{"entries"}, 2, 0, []any{asks(6, private)}}}},
		{name: "a stored call is edited", ops: []any{[]any{"s", []any{"entries", 2, "model", 0, "content", 0, "arguments", "path"}, hush}}, again: true},
		{name: "the live document is replaced", ops: []any{[]any{"s", liveAt(), map[string]any{"generation": map[string]any{"message": map[string]any{"role": "assistant", "content": []any{private}}}}}}},
		{name: "everything is replaced", ops: []any{[]any{"r", map[string]any{"entries": []any{asks(6, private)}, "docs": map[string]any{}}}}},
	}
}

func TestAReaderNeverReceivesWhatTheAgentDidInTheOwnersSpace(t *testing.T) {
	for _, role := range []string{RoleViewer, RoleParticipant} {
		t.Run(role, func(t *testing.T) {
			e, srv, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": role})
			e.addTeamSpace(ws, reader.id)
			var kind string
			if err := e.db.QueryRow("SELECT kind FROM spaces WHERE id = ? AND workspace_id = ? AND owner_id = ?", ownersSpace, ws, owner.id).Scan(&kind); err != nil || kind != "private" {
				t.Fatalf("space %d = %q, %v, want the owner's private one", ownersSpace, kind, err)
			}
			var elsewhere int64
			if err := e.db.QueryRow("INSERT INTO workspaces (name) VALUES ('Elsewhere') RETURNING id").Scan(&elsewhere); err != nil {
				t.Fatal(err)
			}
			if _, err := e.db.Exec("INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Foreign')", foreignSpace, elsewhere); err != nil {
				t.Fatal(err)
			}
			e.svc.heartbeat = time.Hour
			e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }

			stored := []any{
				asks(1, stepCallPart("f1", "read_doc", inSpace(foreignSpace, hush)), stepCallPart("p1", "write_doc", inSpace(ownersSpace, hush)), stepCallPart("t0", "read_doc", inSpace(teamSpace, teamText))),
				answers(2, "p1", "write_doc", saidIn(ownersSpace, hush)),
			}
			e.rt.rawEntries = map[int64][]json.RawMessage{conv.agentIDForTest(t, e): {json.RawMessage(line(stored[0])), json.RawMessage(line(stored[1]))}}
			one := path(ws, fmt.Sprintf("/%d/entries", conv.ID))
			history := reader.expect(http.StatusOK, http.MethodGet, one, nil).Body.String()
			if strings.Contains(history, hush) || strings.Count(history, "private_step") != 3 || !strings.Contains(history, teamText) {
				t.Fatalf("a %s's history = %s", role, history)
			}
			if mine := owner.expect(http.StatusOK, http.MethodGet, one, nil).Body.String(); strings.Contains(mine, "private_step") || strings.Count(mine, hush) < 3 {
				t.Fatalf("the owner's history changed: %s", mine)
			}

			owners, theirs := owner.openEvents(srv, ws, conv.ID), reader.openEvents(srv, ws, conv.ID)
			ownerWatch, feed := e.rt.watch(t, 0), &readerFeed{rt: e.rt, at: 1}
			var ownerView, readerView any
			follow := func(name, l string, again bool, shows string) {
				t.Helper()
				ownerView = replayed(t, ownerView, l)
				ownerWatch.send(t, l)
				feed.send(t, l, ownerView, again)
				if got := owners.next().data; got != l {
					t.Fatalf("%s: the owner's stream changed %s into %s", name, l, got)
				}
				got := theirs.next().data
				if strings.Contains(got, hush) || strings.Contains(got, "write_doc") {
					t.Fatalf("%s: a %s's stream carries the private step: %s", name, role, got)
				}
				if !strings.Contains(got, shows) {
					t.Fatalf("%s: a %s's stream lacks %q: %s", name, role, shows, got)
				}
				readerView = replayed(t, readerView, got)
				if want := readersCopy(t, ownerView); !reflect.DeepEqual(readerView, want) {
					t.Fatalf("%s: a %s has\n%s\nand a new snapshot would be\n%s", name, role, line(readerView), line(want))
				}
			}
			follow("the snapshot", line(map[string]any{"type": "value", "value": map[string]any{"entries": stored, "docs": map[string]any{"pi.live": map[string]any{}}}}), false, teamText)
			for _, step := range stepStream() {
				follow(step.name, opsLine(step.ops...), step.again, step.shows)
			}
		})
	}
}
