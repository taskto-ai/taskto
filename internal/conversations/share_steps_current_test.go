package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

type sharedReading struct {
	t       *testing.T
	e       *env
	srv     *httptest.Server
	owner   *client
	reader  *client
	ws      int64
	conv    Conversation
	stream  *eventStream
	watches int
}

func (r *sharedReading) history(entries ...any) string {
	r.t.Helper()
	raw := make([]json.RawMessage, len(entries))
	for i, entry := range entries {
		raw[i] = json.RawMessage(line(entry))
	}
	r.e.rt.mu.Lock()
	r.e.rt.rawEntries = map[int64][]json.RawMessage{r.conv.agentIDForTest(r.t, r.e): raw}
	r.e.rt.mu.Unlock()
	return r.reader.expect(http.StatusOK, http.MethodGet, path(r.ws, fmt.Sprintf("/%d/entries", r.conv.ID)), nil).Body.String()
}

func (r *sharedReading) sends(l string) string {
	r.t.Helper()
	if r.stream == nil {
		r.stream = r.reader.openEvents(r.srv, r.ws, r.conv.ID)
	}
	r.e.rt.watch(r.t, r.watches).send(r.t, l)
	return r.stream.next().data
}

func (r *sharedReading) sendsAfresh(l string, entries ...any) string {
	r.t.Helper()
	r.e.rt.watch(r.t, r.watches).send(r.t, l)
	r.watches++
	r.e.rt.watch(r.t, r.watches).send(r.t, valueLine(entries...))
	return r.stream.next().data
}

func (r *sharedReading) everywhere(entries ...any) map[string]string {
	r.t.Helper()
	got := map[string]string{"history": r.history(entries...), "snapshot": r.sends(valueLine(entries...))}
	r.sends(valueLine())
	got["live"] = r.sends(opsLine([]any{"p", []any{"entries"}, 0, 0, entries}))
	return got
}

func valueLine(entries ...any) string {
	if entries == nil {
		entries = []any{}
	}
	return line(map[string]any{"type": "value", "value": map[string]any{"entries": entries, "docs": map[string]any{"pi.live": map[string]any{}}}})
}

func eachReader(t *testing.T, check func(t *testing.T, r *sharedReading)) {
	for _, role := range []string{RoleViewer, RoleParticipant} {
		t.Run(role, func(t *testing.T) {
			e, srv, owner, ws, conv := newStreamEnv(t)
			reader := e.invite(owner, ws, "reader@example.com")
			owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": role})
			e.addTeamSpace(ws, reader.id)
			e.svc.heartbeat = time.Hour
			e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
			check(t, &sharedReading{t: t, e: e, srv: srv, owner: owner, reader: reader, ws: ws, conv: conv})
		})
	}
}

func cliAnswers(details map[string]any) []any {
	entry := answers(2, "c1", "cli_turn", "done")
	entry["model"].([]any)[0].(map[string]any)["details"] = details
	return []any{asks(1, stepCallPart("c1", "cli_turn", map[string]any{"cli": "claude"})), entry}
}

func TestALinkToAPrivateDocumentWithholdsTheStepThatCarriesIt(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		to := func(space int, name string) string { return fmt.Sprintf("/w/%d/knowledge/%d:%s.md", r.ws, space, name) }
		private := to(ownersSpace, hush)
		links := map[string]string{
			"plain":                           "[" + hush + "](" + private + ")",
			"an encoded colon":                "[" + hush + "](" + strings.Replace(private, ":", "%3A", 1) + ")",
			"encoded whole":                   "https://example.com/?to=" + url.QueryEscape(private),
			"an encoded route":                "[" + hush + "](" + strings.Replace(private, "knowledge", "%6bnowledge", 1) + ")",
			"the server's address":            "https://taskto.example.com" + private,
			"the server's address, encoded":   "https://taskto.example.com" + strings.Replace(private, ":", "%3a", 1),
			"a space of another workspace":    to(foreignSpace, hush),
			"the download address":            fmt.Sprintf("/api/workspaces/%d/spaces/%d/docs/%s.md?raw=true", r.ws, ownersSpace, hush),
			"another workspace's document":    fmt.Sprintf("/w/%d/knowledge/%d:%s.md", r.ws+1, teamSpace, hush),
			"encoded twice":                   url.QueryEscape(url.QueryEscape(private)),
			"HTML entities":                   strings.NewReplacer("/", "&#x2F;", ":", "&colon;").Replace(private),
			"a conversation":                  fmt.Sprintf("[%s](/w/%d/conversations/5)", hush, r.ws),
			"the owner's files":               fmt.Sprintf("/w/%d/files/%s.pdf", r.ws, hush),
			"a shared link and a private one": to(teamSpace, "plan") + " " + private,
		}
		for name, link := range links {
			steps := map[string][]any{
				"an argument": {asks(1, stepCallPart("c1", "write_doc", map[string]any{"space_id": teamSpace, "path": "a.md", "content": "see " + link})),
					answers(2, "c1", "write_doc", saidIn(teamSpace, "a"))},
				"an argument deep down": {asks(1, stepCallPart("c1", "create_app", map[string]any{"space_id": teamSpace, "definition": map[string]any{"screens": []any{map[string]any{"text": link}}}})),
					answers(2, "c1", "create_app", saidIn(teamSpace, "a"))},
				"a key": {asks(1, stepCallPart("c1", "create_record", map[string]any{"space_id": teamSpace, "data": map[string]any{link: 1}})),
					answers(2, "c1", "create_record", saidIn(teamSpace, "a"))},
				"a result": {asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, "a"))),
					answers(2, "c1", "read_doc", line(map[string]any{"space_id": teamSpace, "content": link}))},
				"an open tool's argument": {asks(1, stepCallPart("c1", "ask_question", map[string]any{"text": link})), answers(2, "c1", "ask_question", "asked")},
				"an open tool's result":   {asks(1, stepCallPart("c1", "app_guide", map[string]any{})), answers(2, "c1", "app_guide", "see "+link)},
				"a change of a CLI turn":  cliAnswers(map[string]any{"changes": []any{map[string]any{"kind": "card", "space": teamSpace, "title": link}}}),
				"the help of a CLI turn":  cliAnswers(map[string]any{"help": map[string]any{"reason": "login", "message": link}}),
			}
			for place, step := range steps {
				for where, got := range r.everywhere(step...) {
					if strings.Contains(got, hush) {
						t.Errorf("%s, %s: the %s names the private document: %s", name, place, where, got)
					}
				}
			}
		}
		shared := "[" + teamText + "](" + to(teamSpace, teamText) + ") at 50% and " + url.QueryEscape(to(teamSpace, teamText))
		for where, got := range r.everywhere(asks(1, stepCallPart("c1", "write_doc", map[string]any{"space_id": teamSpace, "path": "a.md", "content": shared})),
			answers(2, "c1", "write_doc", line(map[string]any{"space_id": teamSpace, "content": shared}))) {
			if strings.Count(got, "["+teamText+"]") != 2 || strings.Contains(got, privateStep) {
				t.Errorf("the %s withholds links to a shared space: %s", where, got)
			}
		}
	})
}

func (r *sharedReading) exec(query string, args ...any) {
	r.t.Helper()
	if _, err := r.e.db.Exec(query, args...); err != nil {
		r.t.Fatal(err)
	}
}

func TestAnOpenStreamDecidesAgainWhenASpaceChanges(t *testing.T) {
	call := asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, teamText)))
	pending := answers(2, "c1", "read_doc", saidIn(teamSpace, hush))
	next := asks(3, stepCallPart("c2", "read_doc", inSpace(teamSpace, hush)))
	appended := func(at int, entry any) string { return opsLine([]any{"p", []any{"entries"}, at, 0, []any{entry}}) }
	removed := func(r *sharedReading) { r.exec("DELETE FROM spaces WHERE id = ?", teamSpace) }
	changes := map[string]func(r *sharedReading){
		"deleted": removed,
		"deleted, its id a private space's": func(r *sharedReading) {
			removed(r)
			r.exec("DELETE FROM spaces WHERE id = ?", ownersSpace)
			r.exec("INSERT INTO spaces (id, workspace_id, kind, owner_id, name) VALUES (?, ?, 'private', ?, 'Personal')", teamSpace, r.ws, r.owner.id)
		},
		"deleted, its id a new shared space's": func(r *sharedReading) {
			removed(r)
			r.exec("INSERT INTO spaces (id, workspace_id, kind, name, created_at) VALUES (?, ?, 'shared', 'New', '2200-01-01T00:00:00.000Z')", teamSpace, r.ws)
			r.e.joinsTeamSpace(r.reader.id)
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			eachReader(t, func(t *testing.T, r *sharedReading) {
				if got := r.sends(valueLine(call)); !strings.Contains(got, teamText) {
					t.Fatalf("the call in the shared space is withheld: %s", got)
				}
				change(r)
				got := r.sendsAfresh(appended(1, pending), call, pending)
				if !strings.HasPrefix(got, `{"type":"value"`) || strings.Contains(got, hush) || strings.Contains(got, teamText) || strings.Contains(got, "read_doc") {
					t.Fatalf("after the change the stream sent %s, want a fresh snapshot with nothing of the space", got)
				}
				if got := r.sends(appended(2, next)); strings.Contains(got, hush) || !strings.Contains(got, privateStep) {
					t.Fatalf("a later call on the same id = %s, want it withheld", got)
				}
				if got := r.history(call, pending, next); strings.Contains(got, hush) || strings.Contains(got, teamText) {
					t.Fatalf("the history = %s, want nothing of the space", got)
				}
			})
		})
	}
}

func TestASharedSpaceWithAnEarlierSpacesIdShowsOnlyWhatIsNewerThanItself(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		r.exec("DELETE FROM spaces WHERE id = ?", teamSpace)
		r.exec("INSERT INTO spaces (id, workspace_id, kind, name, created_at) VALUES (?, ?, 'shared', 'New', '2030-01-01T00:00:00.000Z')", teamSpace, r.ws)
		r.e.joinsTeamSpace(r.reader.id)
		at := func(entry map[string]any, when any) map[string]any {
			message := entry["model"].([]any)[0].(map[string]any)
			message["timestamp"] = when
			if when == nil {
				delete(message, "timestamp")
			}
			return entry
		}
		const before, after = 1893455999999, 1893456000000
		for where, got := range r.everywhere(
			at(asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, hush))), before), at(answers(2, "c1", "read_doc", saidIn(teamSpace, hush)), before),
			at(asks(3, stepCallPart("c2", "read_doc", inSpace(teamSpace, hush))), nil),
			at(asks(4, stepCallPart("c3", "read_doc", inSpace(teamSpace, teamText))), after), at(answers(5, "c3", "read_doc", saidIn(teamSpace, teamText)), after),
		) {
			if strings.Contains(got, hush) || strings.Count(got, `"read_doc"`) != 2 {
				t.Errorf("the %s = %s, want only the step after the space was made", where, got)
			}
		}
	})
}

func TestAReaderGetsOnlyTheDetailsThatAreDecided(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		details := map[string]any{
			"apps": []any{map[string]any{"space": teamSpace, "app": 4}}, "help": map[string]any{"reason": "login", "message": teamText},
			"tools": []any{"mcp__taskto__" + hush}, "toolsPartial": true, "turn": hush, "limited": true, "continued": true, "reopened": true,
			"transcript": hush, "files": []any{hush}, "usage": map[string]any{"input": 77123}, "reason": hush, "private": hush, "a_new_field": hush,
		}
		want := map[string]any{"apps": []any{map[string]any{"space": 3.0, "app": 4.0}}, "help": map[string]any{"reason": "login", "message": teamText}}
		entries := cliAnswers(details)
		if got := readerSnapshot(t, entries...)["entries"].([]any)[1].(map[string]any)["model"].([]any)[0].(map[string]any)["details"]; !reflect.DeepEqual(got, want) {
			t.Errorf("the details = %v, want %v", got, want)
		}
		got := r.everywhere(entries...)
		slot := stepSlot("c1", "cli_turn", "")
		slot["details"] = details
		got["live slot"] = r.sends(opsLine([]any{"s", liveAt("tools"), []any{slot}}))
		got["replaced details"] = r.sends(opsLine([]any{"s", liveAt("tools", 0, "details"), details}))
		for where, got := range got {
			for _, withheld := range []string{hush, "toolsPartial", "limited", "continued", "reopened", "77123", "a_new_field", "private"} {
				if strings.Contains(got, withheld) {
					t.Errorf("the %s carries %q: %s", where, withheld, got)
				}
			}
			if !strings.Contains(got, teamText) || !strings.Contains(got, `"app":4`) {
				t.Errorf("the %s lost the saved app or the help: %s", where, got)
			}
		}
		for _, field := range []string{"tools", "a_new_field", "private"} {
			if got := r.sends(opsLine([]any{"s", liveAt("tools", 0, "details", field), hush})); strings.Contains(got, hush) {
				t.Errorf("a change of %s passes: %s", field, got)
			}
		}
		other := answers(2, "c1", "read_doc", saidIn(teamSpace, teamText))
		other["model"].([]any)[0].(map[string]any)["details"] = map[string]any{"reason": hush}
		for where, got := range r.everywhere(asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, teamText))), other) {
			if strings.Contains(got, hush) || strings.Contains(got, "details") || strings.Count(got, teamText) != 2 {
				t.Errorf("the %s of another tool = %s, want the result with no details", where, got)
			}
		}
	})
}

func TestASpacesNameBesideItsIdDoesNotWithholdAResult(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		edited := func(target map[string]any) []any {
			return []any{asks(1, stepCallPart("c1", "update_app", map[string]any{"space_id": teamSpace, "app_id": 4})),
				answers(2, "c1", "update_app", line(map[string]any{"space_id": teamSpace, "id": 4, "name": teamText, "effect_targets": []any{target}}))}
		}
		for where, got := range r.everywhere(edited(map[string]any{"space_id": teamSpace, "space": "Team", "space_kind": "shared", "board_id": 2, "board": "Sales"})...) {
			if !strings.Contains(got, teamText) || !strings.Contains(got, "Sales") {
				t.Errorf("the %s withholds a result all in shared spaces: %s", where, got)
			}
		}
		for where, got := range r.everywhere(edited(map[string]any{"space_id": ownersSpace, "space": hush, "space_kind": "private"})...) {
			if strings.Contains(got, hush) || strings.Contains(got, teamText) || strings.Count(got, "update_app") != 2 {
				t.Errorf("the %s = %s, want the call and no result, which names a private space", where, got)
			}
		}
		row := map[string]any{"space_id": teamSpace, "data": map[string]any{"space": teamText, "spaces": 2, "Space": nil}}
		for where, got := range r.everywhere(asks(1, stepCallPart("c1", "create_record", row)), answers(2, "c1", "create_record", line(row))) {
			if strings.Count(got, teamText) != 2 {
				t.Errorf("the %s takes a person's own field for a space: %s", where, got)
			}
		}
	})
}

func TestAnOpenStreamTellsASpaceFromALaterOneWithTheSameIdAndTime(t *testing.T) {
	eachReader(t, func(t *testing.T, r *sharedReading) {
		call := asks(1, stepCallPart("c1", "read_doc", inSpace(teamSpace, teamText)))
		var made string
		if err := r.e.db.QueryRow("SELECT created_at FROM spaces WHERE id = ?", teamSpace).Scan(&made); err != nil {
			t.Fatal(err)
		}
		r.sends(valueLine(call))
		r.exec("DELETE FROM spaces WHERE id = ?", teamSpace)
		r.exec("INSERT INTO spaces (id, workspace_id, kind, name, created_at) VALUES (?, ?, 'shared', 'New', ?)", teamSpace, r.ws, made)
		r.e.joinsTeamSpace(r.reader.id)
		if got := r.sendsAfresh(opsLine([]any{"s", []any{"before"}, 1}), call); !strings.HasPrefix(got, `{"type":"value"`) {
			t.Fatalf("the stream sent %s, want a fresh snapshot", got)
		}
	})
}
