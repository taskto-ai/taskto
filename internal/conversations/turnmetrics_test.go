package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const baseMillis = int64(1_800_000_000_000)

func userEntry(id int, at int64) map[string]any {
	return map[string]any{"id": id, "kind": "taskto.input", "model": []any{
		map[string]any{"role": "user", "timestamp": baseMillis + at, "content": []any{map[string]any{"type": "text", "text": "hi"}}},
	}}
}

func usageOf(in, out, read, write any) map[string]any {
	return map[string]any{"input": in, "output": out, "cacheRead": read, "cacheWrite": write}
}

func assistantEntry(id int, at, took int64, stop string, usage any) map[string]any {
	return map[string]any{"id": id, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "timestamp": baseMillis + at, "durationMs": took, "stopReason": stop, "usage": usage,
			"content": []any{map[string]any{"type": "text", "text": "ok"}}},
	}}
}

func cliTurnEntry(id int, at int64, details any, fauxUsage any) map[string]any {
	return map[string]any{"id": id, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "assistant", "timestamp": baseMillis + at, "durationMs": 5, "stopReason": "toolUse", "usage": fauxUsage,
			"content": []any{map[string]any{"type": "toolCall", "id": "c1", "name": "cli_turn", "arguments": map[string]any{"cli": "claude"}}}},
		map[string]any{"role": "toolResult", "toolCallId": "c1", "toolName": "cli_turn", "timestamp": baseMillis + at + 4000, "durationMs": 3990,
			"content": []any{map[string]any{"type": "text", "text": "done"}}, "details": details},
	}}
}

type turnsReply struct {
	Entries []struct {
		ID int64 `json:"id"`
	} `json:"entries"`
	Turns []struct {
		FirstEntry       int64   `json:"first_entry"`
		LastEntry        int64   `json:"last_entry"`
		StartedAt        *string `json:"started_at"`
		EndedAt          *string `json:"ended_at"`
		DurationMS       *int64  `json:"duration_ms"`
		InputTokens      int64   `json:"input_tokens"`
		OutputTokens     int64   `json:"output_tokens"`
		CacheReadTokens  int64   `json:"cache_read_tokens"`
		CacheWriteTokens int64   `json:"cache_write_tokens"`
		LastCall         *struct {
			InputTokens      int64 `json:"input_tokens"`
			CacheReadTokens  int64 `json:"cache_read_tokens"`
			CacheWriteTokens int64 `json:"cache_write_tokens"`
		} `json:"last_call"`
	} `json:"turns"`
}

type turnsEnv struct {
	e     *env
	owner *client
	ws    int64
	conv  Conversation
	url   string
}

func newTurnsEnv(t *testing.T, entries ...map[string]any) *turnsEnv {
	t.Helper()
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	te := &turnsEnv{e: e, owner: owner, ws: ws, conv: conv, url: path(ws, fmt.Sprintf("/%d/entries", conv.ID))}
	te.set(entries...)
	return te
}

func (te *turnsEnv) set(entries ...map[string]any) {
	raw := make([]json.RawMessage, len(entries))
	for i, entry := range entries {
		raw[i] = json.RawMessage(line(entry))
	}
	te.e.rt.mu.Lock()
	defer te.e.rt.mu.Unlock()
	te.e.rt.rawEntries = map[int64][]json.RawMessage{te.conv.agentIDForTest(te.e.t, te.e): raw}
}

func (te *turnsEnv) read(c *client, query string) turnsReply {
	te.e.t.Helper()
	return decode[turnsReply](te.e.t, c.expect(http.StatusOK, http.MethodGet, te.url+query, nil))
}

func TestEachPiTurnReportsItsDurationAndAllFourTokenCounts(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		assistantEntry(2, 100, 900, "toolUse", usageOf(10, 5, 100, 7)),
		assistantEntry(3, 1500, 500, "stop", usageOf(20, 6, 200, 0)),
		userEntry(4, 10_000),
		assistantEntry(5, 10_100, 400, "stop", usageOf(1, 2, 3, 4)),
	)
	got := te.read(te.owner, "")
	if len(got.Turns) != 2 {
		t.Fatalf("turns = %+v, want two", got.Turns)
	}
	one, two := got.Turns[0], got.Turns[1]
	if one.FirstEntry != 1 || one.LastEntry != 3 || one.InputTokens != 30 || one.OutputTokens != 11 || one.CacheReadTokens != 300 || one.CacheWriteTokens != 7 {
		t.Fatalf("first turn = %+v", one)
	}
	if one.DurationMS == nil || *one.DurationMS != 2000 || one.StartedAt == nil || one.EndedAt == nil {
		t.Fatalf("first turn's time = %+v, want 2000 ms", one)
	}
	if two.FirstEntry != 4 || two.LastEntry != 5 || two.InputTokens != 1 || two.OutputTokens != 2 || two.CacheReadTokens != 3 || two.CacheWriteTokens != 4 || two.DurationMS == nil || *two.DurationMS != 500 {
		t.Fatalf("second turn = %+v", two)
	}
}

func TestACLITurnReportsTheCLIsNumbersNotTheFauxAssistants(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		cliTurnEntry(2, 100, map[string]any{"usage": usageOf(11, 22, 33, 44)}, usageOf(900, 900, 900, 900)),
		assistantEntry(3, 4200, 10, "stop", usageOf(800, 800, 800, 800)),
	)
	turn := te.read(te.owner, "").Turns
	if len(turn) != 1 || turn[0].InputTokens != 11 || turn[0].OutputTokens != 22 || turn[0].CacheReadTokens != 33 || turn[0].CacheWriteTokens != 44 {
		t.Fatalf("turn = %+v, want the CLI's 11, 22, 33, 44", turn)
	}
	if turn[0].DurationMS == nil || *turn[0].DurationMS != 4210 {
		t.Fatalf("duration = %v, want 4210", turn[0].DurationMS)
	}
}

func TestAPairedCLICallWithNoUsageNeverFallsBackToTheEstimate(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		cliTurnEntry(2, 100, map[string]any{"transcript": "x"}, usageOf(900, 900, 900, 900)),
		assistantEntry(3, 4200, 10, "stop", usageOf(800, 800, 800, 800)),
	)
	turn := te.read(te.owner, "").Turns
	if len(turn) != 1 || turn[0].InputTokens != 0 || turn[0].OutputTokens != 0 || turn[0].CacheReadTokens != 0 || turn[0].CacheWriteTokens != 0 {
		t.Fatalf("turn = %+v, want zeros", turn)
	}
}

func TestHostileUsageNeverReclassifiesATurnOrBreaksTheRoute(t *testing.T) {
	forged := map[string]any{"id": 3, "kind": "pi.assistant", "model": []any{
		map[string]any{"role": "toolResult", "toolCallId": "nobody", "toolName": "cli_turn", "details": map[string]any{"usage": usageOf(7000, 7000, 7000, 7000)}},
		map[string]any{"role": "assistant", "timestamp": "soon", "stopReason": "stop", "usage": usageOf(4, 3, 2, 1)},
	}}
	te := newTurnsEnv(t, userEntry(1, 0), assistantEntry(2, 10, 10, "toolUse", usageOf(1, 1, 1, 1)), forged)
	turn := te.read(te.owner, "").Turns
	if len(turn) != 1 || turn[0].InputTokens != 5 || turn[0].OutputTokens != 4 || turn[0].CacheReadTokens != 3 || turn[0].CacheWriteTokens != 2 {
		t.Fatalf("turn = %+v, want only the assistants' 5, 4, 3, 2", turn)
	}
	bad := []any{"12", -1, 1.5, 1e300, nil, true, map[string]any{}, []any{1}}
	for _, v := range bad {
		for _, field := range []string{"input", "output", "cacheRead", "cacheWrite"} {
			u := usageOf(1, 1, 1, 1)
			u[field] = v
			te.set(userEntry(1, 0), cliTurnEntry(2, 100, map[string]any{"usage": u}, usageOf(9, 9, 9, 9)), assistantEntry(3, 200, 1, "stop", nil))
			got := te.read(te.owner, "").Turns
			if len(got) != 1 || got[0].InputTokens != 0 || got[0].OutputTokens != 0 || got[0].CacheReadTokens != 0 || got[0].CacheWriteTokens != 0 {
				t.Fatalf("%s = %v: turn = %+v, want no tokens counted", field, v, got)
			}
		}
	}
	te.set(userEntry(1, 0), assistantEntry(2, 10, 1, "stop", usageOf(1e300, -5, 2.5, "x")))
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].InputTokens != 0 || got[0].OutputTokens != 0 {
		t.Fatalf("hostile assistant usage = %+v", got)
	}
}

func TestAHugeCountIsCappedNotWrapped(t *testing.T) {
	big := 1 << 40
	te := newTurnsEnv(t, userEntry(1, 0),
		assistantEntry(2, 10, 1, "toolUse", usageOf(big, 0, 0, 0)),
		assistantEntry(3, 20, 1, "stop", usageOf(big, 0, 0, 0)))
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].InputTokens != int64(big) {
		t.Fatalf("turn = %+v, want the sum capped at %d", got, big)
	}
}

func TestADurationIsNeverNegativeOrGuessed(t *testing.T) {
	te := newTurnsEnv(t,
		map[string]any{"id": 1, "model": []any{map[string]any{"role": "user"}}},
		assistantEntry(2, 100, 5, "stop", usageOf(1, 1, 0, 0)),
		userEntry(3, 5000),
		assistantEntry(4, 100, 5, "stop", usageOf(1, 1, 0, 0)),
	)
	got := te.read(te.owner, "").Turns
	if len(got) != 2 {
		t.Fatalf("turns = %+v", got)
	}
	if got[0].DurationMS != nil || got[0].StartedAt != nil {
		t.Fatalf("a turn with no start time has a duration: %+v", got[0])
	}
	if got[1].DurationMS != nil || got[1].EndedAt == nil {
		t.Fatalf("a turn that ends before it starts has a duration: %+v", got[1])
	}
}

func TestARunningTurnIsNotReportedUntilItHasAnEnd(t *testing.T) {
	waiting := []map[string]any{userEntry(1, 0), assistantEntry(2, 10, 10, "toolUse", usageOf(1, 1, 0, 0))}
	te := newTurnsEnv(t, waiting...)
	if got := te.read(te.owner, "").Turns; len(got) != 0 {
		t.Fatalf("a turn waiting on a tool is reported: %+v", got)
	}
	te.set(userEntry(1, 0))
	if got := te.read(te.owner, "").Turns; len(got) != 0 {
		t.Fatalf("a message with no reply is reported: %+v", got)
	}
	te.set(append(waiting, assistantEntry(3, 30, 10, "stop", usageOf(1, 1, 0, 0)))...)
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].LastEntry != 3 {
		t.Fatalf("a finished turn = %+v", got)
	}
	cli := cliTurnEntry(2, 10, map[string]any{"usage": usageOf(1, 1, 1, 1)}, nil)
	te.set(userEntry(1, 0), cli)
	if got := te.read(te.owner, "").Turns; len(got) != 0 {
		t.Fatalf("a CLI turn before its answer is reported: %+v", got)
	}
}

func TestATurnSplitByAPageIsReportedOnceWithItsWholeNumbers(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		assistantEntry(2, 10, 10, "stop", usageOf(1, 1, 0, 0)),
		userEntry(3, 1000),
		assistantEntry(4, 1010, 10, "toolUse", usageOf(2, 2, 0, 0)),
		assistantEntry(5, 1050, 10, "toolUse", usageOf(3, 3, 0, 0)),
		assistantEntry(6, 1100, 10, "stop", usageOf(4, 4, 0, 0)),
		userEntry(7, 2000),
		assistantEntry(8, 2010, 10, "stop", usageOf(5, 5, 0, 0)),
	)
	newest := te.read(te.owner, "?limit=3")
	if len(newest.Entries) != 3 || len(newest.Turns) != 2 {
		t.Fatalf("newest page = %d entries, turns %+v", len(newest.Entries), newest.Turns)
	}
	split := newest.Turns[0]
	if split.FirstEntry != 3 || split.LastEntry != 6 || split.InputTokens != 9 {
		t.Fatalf("the turn that began before the page = %+v, want all of entries 3 to 6", split)
	}
	middle := te.read(te.owner, "?before=6&limit=3")
	if len(middle.Turns) != 0 {
		t.Fatalf("a page that ends inside a turn = %+v, want it left to the page that holds the turn's end", middle.Turns)
	}
	older := te.read(te.owner, "?before=6&limit=5")
	if len(older.Turns) != 1 || older.Turns[0].FirstEntry != 1 {
		t.Fatalf("older page = %+v, want only the complete first turn, and not the split one", older.Turns)
	}
	oldest := te.read(te.owner, "?before=3")
	if len(oldest.Turns) != 1 || oldest.Turns[0].FirstEntry != 1 || oldest.Turns[0].LastEntry != 2 {
		t.Fatalf("a page ending where the next turn begins = %+v, want that turn reported", oldest.Turns)
	}
}

func TestATurnLongerThanTheLookbackIsLeftOutNotReportedInPart(t *testing.T) {
	entries := []map[string]any{userEntry(1, 0)}
	for id := 2; id <= maxLookbackPages*maxPageEntries+40; id++ {
		entries = append(entries, assistantEntry(id, int64(id), 1, "toolUse", usageOf(1, 1, 0, 0)))
	}
	last := len(entries) + 1
	entries = append(entries, assistantEntry(last, int64(last), 1, "stop", usageOf(1, 1, 0, 0)))
	te := newTurnsEnv(t, entries...)
	if got := te.read(te.owner, "?limit=10").Turns; len(got) != 0 {
		t.Fatalf("a turn whose start is out of reach is reported: %+v", got)
	}
	te.set(append([]map[string]any{userEntry(1, 0)}, entries[1:60]...)...)
	if got := te.read(te.owner, "?limit=10").Turns; len(got) != 0 {
		t.Fatalf("a turn with no end yet is reported: %+v", got)
	}
}

func TestAnEntryWithNoModelNeverEndsOrJoinsATurn(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		map[string]any{"id": 2, "kind": "taskto.note", "data": map[string]any{"text": "hello"}},
		assistantEntry(3, 10, 5, "stop", usageOf(1, 2, 3, 4)),
		map[string]any{"id": 4, "kind": "taskto.note", "model": "nope"},
	)
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].FirstEntry != 1 || got[0].LastEntry != 3 {
		t.Fatalf("turns = %+v", got)
	}
}

func TestOnlyPeopleWhoMayReadTheConversationGetItsTurns(t *testing.T) {
	te := newTurnsEnv(t)
	reader := te.e.invite(te.owner, te.ws, "reader@example.com")
	stranger := te.e.invite(te.owner, te.ws, "stranger@example.com")
	te.e.shareWith(te.owner, te.ws, te.conv.ID, reader)
	te.set(userEntry(1, 0), assistantEntry(2, 10, 5, "stop", usageOf(1, 2, 3, 4)))

	if got := te.read(reader, "").Turns; len(got) != 1 || got[0].CacheWriteTokens != 4 {
		t.Fatalf("a shared reader's turns = %+v", got)
	}
	body := stranger.expect(http.StatusNotFound, http.MethodGet, te.url, nil).Body.String()
	if want := te.owner.expect(http.StatusNotFound, http.MethodGet, path(te.ws, "/999999/entries"), nil).Body.String(); body != want {
		t.Fatalf("a stranger's refusal %s differs from a missing conversation's %s", body, want)
	}

	te.e.rt.onEntries = func() {
		if _, err := te.e.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, te.conv.ID, reader.id); err != nil {
			t.Error(err)
		}
	}
	got := reader.expect(http.StatusNotFound, http.MethodGet, te.url, nil).Body.String()
	if want := body; got != want {
		t.Fatalf("a reader removed during the call got %s, want the refusal %s", got, want)
	}
}

func TestAViewerKeepsTurnNumbersButNotTheCLITranscript(t *testing.T) {
	entry := cliTurnEntry(2, 100, map[string]any{"transcript": "private-notes", "usage": usageOf(1, 2, 3, 4)}, nil)
	te := newTurnsEnv(t)
	reader := te.e.invite(te.owner, te.ws, "reader@example.com")
	te.e.shareWith(te.owner, te.ws, te.conv.ID, reader)
	te.set(userEntry(1, 0), entry, assistantEntry(3, 4200, 10, "stop", nil))
	body := reader.expect(http.StatusOK, http.MethodGet, te.url, nil).Body.String()
	if got := te.read(reader, "").Turns; len(got) != 1 || got[0].OutputTokens != 2 {
		t.Fatalf("the viewer's turns = %+v", got)
	}
	if strings.Contains(body, "private-notes") {
		t.Fatalf("the viewer's page carries the transcript: %s", body)
	}
}

func TestTheOtherReadersOfEntriesAreUnchangedByTurnNumbers(t *testing.T) {
	cli := cliTurnEntry(2, 100, map[string]any{"usage": usageOf(1, 2, 3, 4)}, map[string]any{"input": 9, "output": 8})
	cli["model"].([]any)[0].(map[string]any)["provider"] = "provider-a"
	te := newTurnsEnv(t, userEntry(1, 0), cli)
	var raws []json.RawMessage
	for _, entry := range []map[string]any{userEntry(1, 0), cli} {
		raws = append(raws, json.RawMessage(line(entry)))
	}
	var entries []usageEntry
	for _, raw := range raws {
		var entry usageEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	totals := totalsPerProvider(entries, "engine")
	if got := totals[usageKey{provider: "provider-a"}]; got.input == nil || *got.input != 9 || got.output == nil || *got.output != 8 || got.turns != 1 {
		t.Fatalf("the daily totals of a CLI turn = %+v, want the assistant's 9 and 8, as before", got)
	}
	var seen []json.RawMessage
	list, err := te.e.svc.ExportList(t.Context(), te.ws, te.owner.id)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	err = te.e.svc.ExportEntries(t.Context(), list[0], func(raw json.RawMessage) error {
		seen = append(seen, raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range seen {
		var doc map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil {
			t.Fatalf("an exported entry is not an object: %s", raw)
		}
		if _, derived := doc["turns"]; derived {
			t.Fatalf("an exported entry carries derived turns: %s", raw)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("exported %d entries, want 2", len(seen))
	}
}

type olderRuntime struct {
	Runtime
	older json.RawMessage
}

func (r olderRuntime) Entries(context.Context, int64, int64, int) (json.RawMessage, error) {
	return r.older, nil
}

func TestALookbackThatDoesNotMoveBackwardsReportsNothing(t *testing.T) {
	newest := json.RawMessage(line(map[string]any{
		"entries": []any{assistantEntry(5, 10, 1, "stop", usageOf(1, 1, 0, 0))},
		"before":  4,
	}))
	svc := &Service{exportTimeout: time.Second}
	cases := map[string][]any{
		"an entry at the cursor":  {userEntry(5, 0)},
		"an entry newer":          {userEntry(7, 0)},
		"a repeated ID":           {userEntry(3, 0), userEntry(3, 0)},
		"ids that go back":        {userEntry(4, 0), userEntry(3, 0)},
		"a start that is correct": nil,
	}
	for name, older := range cases {
		page := map[string]any{"entries": older, "before": 2}
		if older == nil {
			page["entries"] = []any{userEntry(3, 0)}
		}
		rt := olderRuntime{older: json.RawMessage(line(page))}
		got := svc.pageTurns(t.Context(), rt, 1, newest, 0)
		if name == "a start that is correct" {
			if len(got) != 1 || got[0].FirstEntry != 3 || got[0].LastEntry != 5 {
				t.Fatalf("%s: turns = %+v", name, got)
			}
			continue
		}
		if len(got) != 0 {
			t.Fatalf("%s: turns = %+v, want none", name, got)
		}
	}
}

func cliCall(id string, details any) []any {
	return []any{
		map[string]any{"role": "assistant", "stopReason": "toolUse", "timestamp": baseMillis + 10,
			"content": []any{map[string]any{"type": "toolCall", "id": id, "name": "cli_turn"}}},
		map[string]any{"role": "toolResult", "toolCallId": id, "toolName": "cli_turn", "timestamp": baseMillis + 20, "details": details},
	}
}

func TestCLITurnDuplicateResultsCountOnceAndEachCallCounts(t *testing.T) {
	first := map[string]any{"usage": usageOf(1, 2, 3, 4)}
	second := map[string]any{"usage": usageOf(10, 20, 30, 40)}
	messages := append(cliCall("a", first), cliCall("b", second)...)
	messages = append(messages, map[string]any{"role": "toolResult", "toolCallId": "a", "toolName": "cli_turn", "timestamp": baseMillis + 30, "details": first})
	te := newTurnsEnv(t, userEntry(1, 0), map[string]any{"id": 2, "model": messages}, assistantEntry(3, 40, 1, "stop", nil))
	turn := te.read(te.owner, "").Turns
	if len(turn) != 1 || turn[0].InputTokens != 11 || turn[0].OutputTokens != 22 || turn[0].CacheReadTokens != 33 || turn[0].CacheWriteTokens != 44 {
		t.Fatalf("turn = %+v, want both calls once: 11, 22, 33, 44", turn)
	}
}

func TestAMessageWithNoRecordedDurationGivesNoEndOrDuration(t *testing.T) {
	old := assistantEntry(2, 100, 0, "stop", usageOf(1, 1, 0, 0))
	delete(old["model"].([]any)[0].(map[string]any), "durationMs")
	te := newTurnsEnv(t, userEntry(1, 0), old)
	got := te.read(te.owner, "").Turns
	if len(got) != 1 || got[0].StartedAt == nil || got[0].EndedAt != nil || got[0].DurationMS != nil {
		t.Fatalf("turn = %+v, want a start and no end or duration", got)
	}
	if got[0].InputTokens != 1 {
		t.Fatalf("the counts were lost with the duration: %+v", got[0])
	}
}

func TestAFinishedTurnBeforeANoteAtAPageBoundaryIsReported(t *testing.T) {
	note := map[string]any{"id": 3, "kind": "taskto.note", "data": map[string]any{"text": "hello"}}
	te := newTurnsEnv(t,
		userEntry(1, 0),
		assistantEntry(2, 10, 10, "stop", usageOf(1, 1, 0, 0)),
		note,
		userEntry(4, 1000),
		assistantEntry(5, 1010, 10, "stop", usageOf(2, 2, 0, 0)),
	)
	newest := te.read(te.owner, "?limit=3")
	if len(newest.Turns) != 1 || newest.Turns[0].FirstEntry != 4 {
		t.Fatalf("newest page = %+v", newest.Turns)
	}
	older := te.read(te.owner, "?before=3")
	if len(older.Turns) != 1 || older.Turns[0].FirstEntry != 1 || older.Turns[0].LastEntry != 2 {
		t.Fatalf("the page before a note = %+v, want the finished turn", older.Turns)
	}
	te.set(userEntry(1, 0), assistantEntry(2, 10, 10, "toolUse", usageOf(1, 1, 0, 0)), note, userEntry(4, 1000))
	if got := te.read(te.owner, "?before=3").Turns; len(got) != 0 {
		t.Fatalf("a turn still waiting on a tool is reported: %+v", got)
	}
}

func lastOf(input, read, write any) map[string]any {
	return map[string]any{"input": input, "cacheRead": read, "cacheWrite": write}
}

func cliUsageWithLast(total, last any) map[string]any {
	u := usageOf(0, 0, 0, 0)
	for k, v := range total.(map[string]any) {
		u[k] = v
	}
	u["last"] = last
	return map[string]any{"usage": u}
}

func wantLastCall(t *testing.T, turn turnsReply, input, read, write int64) {
	t.Helper()
	if len(turn.Turns) != 1 || turn.Turns[0].LastCall == nil {
		t.Fatalf("turns = %+v, want one with a last call", turn.Turns)
	}
	got := turn.Turns[0].LastCall
	if got.InputTokens != input || got.CacheReadTokens != read || got.CacheWriteTokens != write {
		t.Fatalf("last call = %+v, want %d, %d, %d", got, input, read, write)
	}
}

func TestAPiTurnWithThreeCallsReportsTheLastCallNotTheSum(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		assistantEntry(2, 100, 900, "toolUse", usageOf(10, 5, 1000, 70)),
		assistantEntry(3, 1500, 500, "toolUse", usageOf(20, 6, 2000, 0)),
		assistantEntry(4, 2500, 500, "stop", usageOf(30, 7, 3000, 5)),
	)
	got := te.read(te.owner, "")
	if one := got.Turns[0]; one.InputTokens != 60 || one.CacheReadTokens != 6000 {
		t.Fatalf("the totals must stay the sums: %+v", one)
	}
	wantLastCall(t, got, 30, 3000, 5)
}

func TestAPiTurnSkipsAFinalMessageWithNoUsableCounts(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		assistantEntry(2, 100, 900, "toolUse", usageOf(10, 5, 1000, 70)),
		assistantEntry(3, 1500, 500, "error", usageOf(0, 0, 0, 0)),
	)
	wantLastCall(t, te.read(te.owner, ""), 10, 1000, 70)
	te.set(userEntry(1, 0), assistantEntry(2, 100, 900, "stop", usageOf(-1, 5, "x", 7)))
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].LastCall != nil {
		t.Fatalf("turns = %+v, want no last call", got)
	}
}

func TestACLITurnReportsTheCLIsLastCallNotTheTotalsOrTheFauxAssistants(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		cliTurnEntry(2, 100, cliUsageWithLast(usageOf(900, 22, 3000, 400), lastOf(11, 33, 44)), usageOf(800, 800, 800, 800)),
		assistantEntry(3, 4200, 10, "stop", usageOf(700, 700, 700, 700)),
	)
	got := te.read(te.owner, "")
	if turn := got.Turns[0]; turn.InputTokens != 900 || turn.CacheReadTokens != 3000 {
		t.Fatalf("the totals must stay the CLI's sums: %+v", turn)
	}
	wantLastCall(t, got, 11, 33, 44)
}

func TestACLITurnWithNoLastCallFigureHasNoLastCallNeverTheTotals(t *testing.T) {
	te := newTurnsEnv(t,
		userEntry(1, 0),
		cliTurnEntry(2, 100, map[string]any{"usage": usageOf(11, 22, 33, 44)}, usageOf(900, 900, 900, 900)),
		assistantEntry(3, 4200, 10, "stop", usageOf(800, 800, 800, 800)),
	)
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].InputTokens != 11 || got[0].LastCall != nil {
		t.Fatalf("turns = %+v, want the totals and no last call", got)
	}
}

func TestTheLastCliCallOfATurnDecidesItsLastCall(t *testing.T) {
	first := cliUsageWithLast(usageOf(1, 2, 3, 4), lastOf(1, 1, 1))
	second := cliUsageWithLast(usageOf(10, 20, 30, 40), lastOf(7, 8, 9))
	messages := append(cliCall("a", first), cliCall("b", second)...)
	te := newTurnsEnv(t, userEntry(1, 0), map[string]any{"id": 2, "model": messages}, assistantEntry(3, 40, 1, "stop", nil))
	wantLastCall(t, te.read(te.owner, ""), 7, 8, 9)
	noFigure := append(cliCall("a", first), cliCall("b", map[string]any{"usage": usageOf(10, 20, 30, 40)})...)
	te.set(userEntry(1, 0), map[string]any{"id": 2, "model": noFigure}, assistantEntry(3, 40, 1, "stop", nil))
	if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].LastCall != nil {
		t.Fatalf("turns = %+v, a final call with no figure leaves none", got)
	}
}

func TestHostileLastCallFiguresAreNeverReported(t *testing.T) {
	for name, last := range map[string]any{
		"negative":      lastOf(-1, 0, 0),
		"fractional":    lastOf(1.5, 0, 0),
		"text":          lastOf("9", 0, 0),
		"missing":       map[string]any{"input": 5},
		"too large":     lastOf(float64(1<<41), 0, 0),
		"not an object": []any{1, 2, 3},
		"all zero":      lastOf(0, 0, 0),
	} {
		te := newTurnsEnv(t,
			userEntry(1, 0),
			cliTurnEntry(2, 100, cliUsageWithLast(usageOf(1, 2, 3, 4), last), nil),
			assistantEntry(3, 4200, 10, "stop", nil),
		)
		if got := te.read(te.owner, "").Turns; len(got) != 1 || got[0].LastCall != nil || got[0].InputTokens != 1 {
			t.Errorf("%s: turns = %+v, want the totals and no last call", name, got)
		}
	}
}

func TestOnlyReadersGetTheLastCallAndAViewerGetsItToo(t *testing.T) {
	te := newTurnsEnv(t)
	reader := te.e.invite(te.owner, te.ws, "reader@example.com")
	stranger := te.e.invite(te.owner, te.ws, "stranger@example.com")
	te.e.shareWith(te.owner, te.ws, te.conv.ID, reader)
	te.set(userEntry(1, 0), assistantEntry(2, 10, 5, "stop", usageOf(1, 2, 3, 4)))
	wantLastCall(t, te.read(reader, ""), 1, 3, 4)
	body := stranger.expect(http.StatusNotFound, http.MethodGet, te.url, nil).Body.String()
	if strings.Contains(body, "last_call") {
		t.Fatalf("a stranger's refusal carries a last call: %s", body)
	}
}
