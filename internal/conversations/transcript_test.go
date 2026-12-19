package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

func usageEntries(first, last int64) []json.RawMessage {
	var entries []json.RawMessage
	for id := first; id <= last; id++ {
		entries = append(entries, json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"pi.assistant","model":[{"role":"assistant","provider":"provider-a","usage":{"input":3,"output":2}}]}`, id)))
	}
	return entries
}

func agentUsage(t *testing.T, e *env, user int64) (input, output, turns int64) {
	t.Helper()
	err := e.db.QueryRow(`SELECT coalesce(sum(input_tokens), 0), coalesce(sum(output_tokens), 0), coalesce(sum(turns), 0) FROM agent_usage_daily WHERE user_id = ? AND source = 'agent'`, user).Scan(&input, &output, &turns)
	if err != nil {
		t.Fatal(err)
	}
	return input, output, turns
}

func clearUsageMark(t *testing.T, e *env, conversation int64) {
	t.Helper()
	if _, err := e.db.Exec(`UPDATE conversations SET usage_mark = NULL WHERE id = ?`, conversation); err != nil {
		t.Fatal(err)
	}
}

func TestAgentTurnRecordsAssistantUsageFromDurableEntries(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"hi"}]}`),
		json.RawMessage(`{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","provider":"provider-a","usage":{"input":3,"output":2}}]}`),
		json.RawMessage(`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","provider":"provider-a","usage":{"input":4,"output":3}}]}`),
	}}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	if input, output, turns := agentUsage(t, e, owner.id); input != 7 || output != 5 || turns != 1 {
		t.Fatalf("recorded usage = %d input, %d output, %d turns", input, output, turns)
	}
}

func TestAgentUsageIsCountedOnceWhenCollectorsOverlap(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: usageEntries(1, 4)}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	clearUsageMark(t, e, c.ID)
	for _, cursor := range []int64{0, 4} {
		if err := e.svc.startUsageMark(context.Background(), c.ID, cursor); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if input, output, _ := agentUsage(t, e, owner.id); input != 12 || output != 8 {
		t.Fatalf("recorded usage = %d input, %d output", input, output)
	}
	e.rt.rawEntries[agent] = usageEntries(1, 5)
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	if input, output, _ := agentUsage(t, e, owner.id); input != 15 || output != 10 {
		t.Fatalf("usage after a later reply = %d input, %d output", input, output)
	}
}

func TestTheMarkStaysWhereItWasWhenTheTotalsCannotBeWritten(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: usageEntries(1, 4)}
	broken := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws + 1000, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, broken, "script"); err == nil {
		t.Fatal("recording for a workspace that does not exist succeeded")
	}
	var mark sql.NullInt64
	if err := e.db.QueryRow(`SELECT usage_mark FROM conversations WHERE id = ?`, c.ID).Scan(&mark); err != nil || !mark.Valid || mark.Int64 != 0 {
		t.Fatalf("mark after a failed record = %+v, %v", mark, err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	if input, output, _ := agentUsage(t, e, owner.id); input != 12 || output != 8 {
		t.Fatalf("usage after the retry = %d input, %d output", input, output)
	}
}

func TestAgentUsageReadsEveryEntryAcrossPages(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	count := int64(maxPageEntries)*2 + 30
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: usageEntries(1, count)}
	if _, err := e.db.Exec(`UPDATE conversations SET usage_mark = 5 WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	want := count - 5
	if input, output, _ := agentUsage(t, e, owner.id); input != 3*want || output != 2*want {
		t.Fatalf("recorded usage = %d input, %d output, want %d and %d", input, output, 3*want, 2*want)
	}
}

func TestAgentUsageCountsOneTurnPerUserMessage(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		json.RawMessage(`{"id":1,"model":[{"role":"user","content":"a"}]}`),
		json.RawMessage(`{"id":2,"model":[{"role":"assistant","provider":"provider-a","usage":{"input":1,"output":1}}]}`),
		json.RawMessage(`{"id":3,"model":[{"role":"toolResult","toolName":"search"}]}`),
		json.RawMessage(`{"id":4,"model":[{"role":"assistant","provider":"provider-a","usage":{"input":1,"output":1}}]}`),
		json.RawMessage(`{"id":5,"model":[{"role":"user","content":"b"}]}`),
		json.RawMessage(`{"id":6,"model":[{"role":"assistant","provider":"provider-a","usage":{"input":1,"output":1}}]}`),
	}}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	if input, _, turns := agentUsage(t, e, owner.id); input != 3 || turns != 2 {
		t.Fatalf("usage = %d input, %d turns", input, turns)
	}
}

func TestSendWithoutAMarkFailsWhenTheEntriesCannotBeRead(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	if _, err := e.db.Exec(`UPDATE conversations SET usage_mark = NULL WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	agent := c.agentIDForTest(t, e)
	e.rt.err = errors.New("entries unavailable")
	if err := e.svc.ensureUsageMark(context.Background(), e.rt, c.ID, agent); err == nil {
		t.Fatal("ensureUsageMark succeeded without reading the entries")
	}
	var mark sql.NullInt64
	if err := e.db.QueryRow(`SELECT usage_mark FROM conversations WHERE id = ?`, c.ID).Scan(&mark); err != nil || mark.Valid {
		t.Fatalf("mark = %+v, %v", mark, err)
	}
	e.rt.err = nil
	if err := e.svc.ensureUsageMark(context.Background(), e.rt, c.ID, agent); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRow(`SELECT usage_mark FROM conversations WHERE id = ?`, c.ID).Scan(&mark); err != nil || !mark.Valid {
		t.Fatalf("mark = %+v, %v", mark, err)
	}
}

func TestAgentUsageNeedsAStartingMark(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: usageEntries(1, 3)}
	clearUsageMark(t, e, c.ID)
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	if input, _, turns := agentUsage(t, e, owner.id); input != 0 || turns != 0 {
		t.Fatalf("usage without a mark = %d input, %d turns", input, turns)
	}
}

func TestTranscriptIsWhatWasSaid(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "where is the quokka?"})
	e.rt.mu.Lock()
	e.rt.replies = map[int64][]agentrt.Message{agent: {
		{Role: "toolResult", Text: "a card's text the user can read, from a tool"},
		{Role: "assistant", Text: "on the island"},
		{Role: "system", Text: "the system prompt"},
		{Role: "assistant", Text: "  "},
	}}
	e.rt.mu.Unlock()

	got, err := e.svc.Transcript(context.Background(), agent)
	if err != nil || got != "where is the quokka?\non the island\n" {
		t.Fatalf("transcript = %q, %v", got, err)
	}
}

func TestTranscriptSaysWhyItIsNotThere(t *testing.T) {
	off := newEnv(t, true)
	if _, err := off.svc.Transcript(context.Background(), 1); !errors.Is(err, ErrNoTranscript) || !errors.Is(err, ErrRuntimeDown) {
		t.Fatalf("with the agent runtime off: %v", err)
	}

	e := newEnv(t, false)
	e.rt.err = errors.New("broken")
	if _, err := e.svc.Transcript(context.Background(), 1); !errors.Is(err, ErrNoTranscript) || !errors.Is(err, ErrRuntimeDown) || errors.Is(err, ErrGone) {
		t.Fatalf("with an agent runtime that doesn't answer: %v", err)
	}
	e.rt.err = &agentrt.StatusError{Code: http.StatusInternalServerError, Status: "500", Message: "boom"}
	if _, err := e.svc.Transcript(context.Background(), 1); !errors.Is(err, ErrNoTranscript) || errors.Is(err, ErrRuntimeDown) || errors.Is(err, ErrGone) {
		t.Fatalf("with a refused conversation: %v", err)
	}
	e.rt.err = &agentrt.StatusError{Code: http.StatusNotFound, Status: "404 Not Found", Message: "unknown conversation"}
	if _, err := e.svc.Transcript(context.Background(), 1); !errors.Is(err, ErrGone) {
		t.Fatalf("with an unknown conversation: %v", err)
	}
	e.svc.agent = func(context.Context) (Runtime, error) { return nil, errors.New("starting") }
	e.svc.readyWait = 10 * time.Millisecond
	if _, err := e.svc.Transcript(context.Background(), 1); !errors.Is(err, ErrNoTranscript) || !errors.Is(err, ErrRuntimeDown) {
		t.Fatalf("with the agent runtime starting: %v", err)
	}
}

func TestSendMarksTheConversationAgainWhenTheTurnEnds(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	updated := func() string {
		t.Helper()
		var at string
		if err := e.db.QueryRow(`SELECT updated_at FROM conversations WHERE id = ?`, c.ID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	if _, err := e.db.Exec(`UPDATE conversations SET updated_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	var queued int
	if _, err := e.db.Exec(`DELETE FROM search_conversation_queue`); err != nil {
		t.Fatal(err)
	}
	inQueue := func() bool {
		var n int
		if err := e.db.QueryRow(`SELECT count(*) FROM search_conversation_queue WHERE conversation_id = ?`, c.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	e.rt.settle = make(chan struct{})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	waitFor(t, "the turn to be waited for", func() bool { return e.rt.waited.Load() == 1 })
	if updated() == "2020-01-01T00:00:00.000Z" {
		t.Fatal("the send didn't mark the conversation")
	}
	if err := e.db.QueryRow(`SELECT revision FROM search_conversation_revisions WHERE conversation_id = ?`, c.ID).Scan(&queued); err != nil || queued != 3 || !inQueue() {
		t.Fatalf("queued after the send: revision %d (queued %v), %v: want 1 for the creation, 2 for the test's reset and 3 for the send", queued, inQueue(), err)
	}

	close(e.rt.settle)
	waitFor(t, "the turn's end to mark the conversation", func() bool {
		return e.db.QueryRow(`SELECT revision FROM search_conversation_revisions WHERE conversation_id = ?`, c.ID).Scan(&queued) == nil && queued == 4
	})

	e.rt.settle = make(chan struct{})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "again"})
	waitFor(t, "the second turn to be waited for", func() bool { return e.rt.waited.Load() == 2 })
	e.svc.EndStreams()
	time.Sleep(50 * time.Millisecond)
	if err := e.db.QueryRow(`SELECT revision FROM search_conversation_revisions WHERE conversation_id = ?`, c.ID).Scan(&queued); err != nil || queued != 5 {
		t.Fatalf("after a turn cut short by shutdown: revision %d, %v (the send's mark only)", queued, err)
	}
}

func revisionOf(t *testing.T, e *env, id int64) int {
	t.Helper()
	var rev int
	if err := e.db.QueryRow(`SELECT revision FROM search_conversation_revisions WHERE conversation_id = ?`, id).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestAMarkIsOnlyOfTheConversationItWasFor(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	var agentID int64
	if err := e.db.QueryRow(`SELECT agent_id FROM conversations WHERE id = ?`, c.ID).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	before := revisionOf(t, e, c.ID)
	if err := e.svc.touch(context.Background(), c.ID, agentID+1000, false); err != nil {
		t.Fatal(err)
	}
	if got := revisionOf(t, e, c.ID); got != before {
		t.Fatalf("a mark for another conversation moved the revision from %d to %d", before, got)
	}
	if err := e.svc.touch(context.Background(), c.ID, agentID, false); err != nil {
		t.Fatal(err)
	}
	if got := revisionOf(t, e, c.ID); got != before+1 {
		t.Fatalf("the conversation's own mark moved the revision from %d to %d", before, got)
	}
}

func TestAFailedWaitMarksNothing(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.waitErr = &agentrt.StatusError{Code: http.StatusNotFound, Status: "404 Not Found", Message: "unknown submission"}
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	waitFor(t, "the turn to be waited for", func() bool { return e.rt.waited.Load() == 1 })
	sent := revisionOf(t, e, c.ID)
	time.Sleep(100 * time.Millisecond)
	if got := revisionOf(t, e, c.ID); got != sent {
		t.Fatalf("a failed wait marked the conversation: revision %d, want the send's %d", got, sent)
	}
}

func sendEntries(first int64, provider string, input, output int64) []json.RawMessage {
	return []json.RawMessage{
		json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"pi.user","model":[{"role":"user","content":"hi"}]}`, first)),
		json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"pi.assistant","model":[{"role":"assistant","provider":%q,"usage":{"input":%d,"output":%d}}]}`, first+1, provider, input, output)),
	}
}

const unreported = -1

func usageByProvider(t *testing.T, e *env, user int64) map[string][3]int64 {
	t.Helper()
	rows, err := e.db.Query(`SELECT engine, ifnull(sum(input_tokens), -1), ifnull(sum(output_tokens), -1), sum(turns) FROM agent_usage_daily WHERE user_id = ? AND source = 'agent' GROUP BY engine`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][3]int64{}
	for rows.Next() {
		var engine string
		var v [3]int64
		if err := rows.Scan(&engine, &v[0], &v[1], &v[2]); err != nil {
			t.Fatal(err)
		}
		got[engine] = v
	}
	return got
}

func TestEachSendIsCreditedToTheProviderOfItsOwnReply(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	var entries []json.RawMessage
	entries = append(entries, sendEntries(1, "provider-a", 3, 2)...)
	entries = append(entries, sendEntries(3, "provider-b", 10, 5)...)
	entries = append(entries, sendEntries(5, "provider-b", 1, 1)...)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: entries}
	clearUsageMark(t, e, c.ID)
	if err := e.svc.startUsageMark(context.Background(), c.ID, 0); err != nil {
		t.Fatal(err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	got := usageByProvider(t, e, owner.id)
	if got["provider-a"] != [3]int64{3, 2, 1} || got["provider-b"] != [3]int64{11, 6, 2} || len(got) != 2 {
		t.Fatalf("usage per provider = %v, want provider-a 3/2/1 and provider-b 11/6/2", got)
	}
}

func TestASendThatWasNeverAnsweredIsCreditedToTheEngineOfTheSend(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	entries := append(sendEntries(1, "provider-a", 3, 2), json.RawMessage(`{"id":3,"kind":"pi.user","model":[{"role":"user","content":"again"}]}`))
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: entries}
	clearUsageMark(t, e, c.ID)
	if err := e.svc.startUsageMark(context.Background(), c.ID, 0); err != nil {
		t.Fatal(err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	got := usageByProvider(t, e, owner.id)
	if got["provider-a"] != [3]int64{3, 2, 1} || got["script"] != [3]int64{unreported, unreported, 1} || len(got) != 2 {
		t.Fatalf("usage per provider = %v", got)
	}
}

func TestATurnLeftUnrecordedByARestartIsCountedOnceWithTheNextRecording(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: sendEntries(1, "provider-a", 3, 2)}
	clearUsageMark(t, e, c.ID)
	if err := e.svc.startUsageMark(context.Background(), c.ID, 0); err != nil {
		t.Fatal(err)
	}
	if input, output, turns := agentUsage(t, e, owner.id); input != 0 || output != 0 || turns != 0 {
		t.Fatalf("usage %d/%d/%d before any recording", input, output, turns)
	}
	e.rt.rawEntries[agent] = append(e.rt.rawEntries[agent], sendEntries(3, "provider-a", 10, 5)...)
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	for range 2 {
		if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
			t.Fatal(err)
		}
	}
	if input, output, turns := agentUsage(t, e, owner.id); input != 13 || output != 7 || turns != 2 {
		t.Fatalf("usage = %d input, %d output, %d turns, want both turns once", input, output, turns)
	}
}

func TestASendWithNoReplyBeforeTheNextSendIsNotCreditedToTheNextRepliesProvider(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	entries := []json.RawMessage{json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"lost"}]}`)}
	entries = append(entries, sendEntries(2, "provider-b", 10, 5)...)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: entries}
	clearUsageMark(t, e, c.ID)
	if err := e.svc.startUsageMark(context.Background(), c.ID, 0); err != nil {
		t.Fatal(err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	got := usageByProvider(t, e, owner.id)
	if got["provider-b"] != [3]int64{10, 5, 1} || got["script"] != [3]int64{unreported, unreported, 1} || len(got) != 2 {
		t.Fatalf("usage per provider = %v, want the answered send to provider-b and the lost one to script", got)
	}
}

func inputEntry(id int64, provider, text string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"taskto.input","data":{"v":1,"author":1,"provider":%q},"model":[{"role":"user","content":%q}]}`, id, provider, text))
}

func TestARestartAfterAnUnansweredSendKeepsItsOriginalProvider(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	entries := []json.RawMessage{inputEntry(1, "provider-a", "lost to a restart"), inputEntry(2, "provider-b", "answered")}
	entries = append(entries, sendEntries(3, "provider-b", 10, 5)[1])
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: entries}
	clearUsageMark(t, e, c.ID)
	if err := e.svc.startUsageMark(context.Background(), c.ID, 0); err != nil {
		t.Fatal(err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "provider-b"); err != nil {
		t.Fatal(err)
	}
	got := usageByProvider(t, e, owner.id)
	if got["provider-a"] != [3]int64{unreported, unreported, 1} || got["provider-b"] != [3]int64{10, 5, 1} || len(got) != 2 {
		t.Fatalf("usage per provider = %v, want provider-a unreported with one turn and provider-b 10/5/1", got)
	}
}

func TestASendRecordsTheProviderItWasSentOnInItsInputEntry(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	send := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	thisWS := fmt.Sprintf("ws%d-gateway", ws)
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "plain"})
	owner.expect(http.StatusAccepted, http.MethodPost, send, mention(thisWS, "m", "switched"))
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "plain again"})
	e.rt.mu.Lock()
	inputs := e.rt.inputs[c.agentIDForTest(t, e)]
	e.rt.mu.Unlock()
	var got []string
	for _, in := range inputs {
		var data struct {
			Provider string `json:"provider"`
		}
		if in.Entry == nil || json.Unmarshal(in.Entry.Data, &data) != nil {
			t.Fatalf("input entry = %+v", in.Entry)
		}
		got = append(got, data.Provider)
	}
	if want := []string{defaultModel.Provider, thisWS, thisWS}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("providers recorded in the input entries = %q, want %q", got, want)
	}
}

func TestAUserEntryOnTheOlderPageIsPairedWithItsReplyOnTheNewerPage(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	entries := sendEntries(1, "provider-a", 3, 2)
	for id := int64(3); id <= int64(maxPageEntries)+1; id++ {
		entries = append(entries, json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"pi.note"}`, id)))
	}
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: entries}
	clearUsageMark(t, e, c.ID)
	if err := e.svc.startUsageMark(context.Background(), c.ID, 0); err != nil {
		t.Fatal(err)
	}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	got := usageByProvider(t, e, owner.id)
	if got["provider-a"] != [3]int64{3, 2, 1} || len(got) != 1 {
		t.Fatalf("usage per provider = %v, want provider-a 3/2/1 only", got)
	}
}

func TestAgentUsageKeepsTheModelCacheCountsAndFundingOfEachProvider(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	if _, err := e.db.Exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, api_key, models) VALUES (?, 'acme', 'Acme', 'openai-compatible', 'http://127.0.0.1:1/v1', x'0102', '[]')`, ws); err != nil {
		t.Fatal(err)
	}
	workspaceKey := fmt.Sprintf("ws%d-acme", ws)
	personal := fmt.Sprintf("u%d-mine", owner.id)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"hi"}]}`),
		json.RawMessage(fmt.Sprintf(`{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","provider":%q,"model":"big","usage":{"input":3,"output":2,"cacheRead":5,"cacheWrite":1}}]}`, workspaceKey)),
		json.RawMessage(fmt.Sprintf(`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","provider":%q,"model":"big","usage":{"input":4,"output":3,"cacheRead":6,"cacheWrite":0}}]}`, workspaceKey)),
		json.RawMessage(fmt.Sprintf(`{"id":4,"kind":"pi.assistant","model":[{"role":"assistant","provider":%q,"model":"small","usage":{"input":7,"output":1}}]}`, personal)),
		json.RawMessage(`{"id":5,"kind":"pi.assistant","model":[{"role":"assistant","provider":"server-wide","usage":{"input":1,"output":1}}]}`),
	}}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	type row struct {
		engine, model, funding string
		input                  int64
		read, write            sql.NullInt64
	}
	rows, err := e.db.Query(`SELECT engine, model, funding, input_tokens, cache_read_tokens, cache_write_tokens FROM agent_usage_daily WHERE user_id = ? AND source = 'agent' ORDER BY engine`, owner.id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.engine, &r.model, &r.funding, &r.input, &r.read, &r.write); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	want := []row{
		{"server-wide", "", "", 1, sql.NullInt64{}, sql.NullInt64{}},
		{personal, "small", "personal_provider", 7, sql.NullInt64{}, sql.NullInt64{}},
		{workspaceKey, "big", "workspace_key", 7, sql.NullInt64{Int64: 11, Valid: true}, sql.NullInt64{Int64: 1, Valid: true}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("usage rows = %+v, want %+v", got, want)
	}
}

func perMessageUsage(t *testing.T, id int64, provider, model, usage string) usageEntry {
	t.Helper()
	var u messageUsage
	if err := json.Unmarshal([]byte(usage), &u); err != nil {
		t.Fatal(err)
	}
	return usageEntry{ID: id, Model: []usageMessage{{Role: "assistant", Provider: provider, Model: model, Usage: &u}}}
}

func TestAgentUsageNeverTurnsAnUnreportedCacheCountIntoZero(t *testing.T) {
	entries := []usageEntry{perMessageUsage(t, 1, "p", "", `{"input":1,"output":1,"cacheRead":"many","cacheWrite":-3}`)}
	got := totalsPerProvider(entries, "engine")[usageKey{provider: "p"}]
	if got.cacheRead != nil || got.cacheWrite != nil {
		t.Fatalf("cache counts = %v and %v, want both unknown", got.cacheRead, got.cacheWrite)
	}
}

func TestAgentUsageKeepsAnUnreportedInputOrOutputUnknown(t *testing.T) {
	for name, tc := range map[string]struct {
		usage         string
		input, output bool
	}{
		"both":          {`{"input":3,"output":4}`, true, true},
		"input only":    {`{"input":3}`, true, false},
		"output only":   {`{"output":4}`, false, true},
		"neither":       {`{}`, false, false},
		"reported zero": {`{"input":0,"output":0}`, true, true},
	} {
		got := totalsPerProvider([]usageEntry{perMessageUsage(t, 1, "p", "", tc.usage)}, "engine")[usageKey{provider: "p"}]
		if (got.input != nil) != tc.input || (got.output != nil) != tc.output {
			t.Errorf("%s: input %v output %v, want reported %v and %v", name, got.input, got.output, tc.input, tc.output)
		}
	}
}

func TestAnUnansweredTurnCountsNoTokensAtAll(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		inputEntry(1, "unanswered", "lost"),
		inputEntry(2, "half", "answered"),
		json.RawMessage(`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","provider":"half","usage":{"input":3}}]}`),
	}}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	rows, err := e.db.Query(`SELECT engine, input_tokens, output_tokens, turns FROM agent_usage_daily WHERE user_id = ? AND source = 'agent' ORDER BY engine`, owner.id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		engine        string
		input, output sql.NullInt64
		turns         int64
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.engine, &r.input, &r.output, &r.turns); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	want := []row{
		{"half", sql.NullInt64{Int64: 3, Valid: true}, sql.NullInt64{}, 1},
		{"unanswered", sql.NullInt64{}, sql.NullInt64{}, 1},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("usage rows = %+v, want %+v", got, want)
	}
}

func TestAKeylessWorkspaceProviderHasNoFunding(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	if _, err := e.db.Exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, api_key, models) VALUES (?, 'local', 'Local', 'openai-compatible', 'http://127.0.0.1:1/v1', NULL, '[]')`, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, api_key, models) VALUES (?, 'cloud', 'Cloud', 'openai-compatible', 'http://127.0.0.1:1/v1', x'0102', '[]')`, ws); err != nil {
		t.Fatal(err)
	}
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	keyless, keyed := fmt.Sprintf("ws%d-local", ws), fmt.Sprintf("ws%d-cloud", ws)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		json.RawMessage(fmt.Sprintf(`{"id":1,"kind":"pi.assistant","model":[{"role":"assistant","provider":%q,"usage":{"input":1,"output":1}}]}`, keyless)),
		json.RawMessage(fmt.Sprintf(`{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","provider":%q,"usage":{"input":1,"output":1}}]}`, keyed)),
	}}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	funding := map[string]string{}
	rows, err := e.db.Query(`SELECT engine, funding FROM agent_usage_daily WHERE user_id = ?`, owner.id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var engine, f string
		if err := rows.Scan(&engine, &f); err != nil {
			t.Fatal(err)
		}
		funding[engine] = f
	}
	if funding[keyless] != "" || funding[keyed] != "workspace_key" {
		t.Fatalf("funding = %v, want none for the keyless provider and workspace_key for the keyed one", funding)
	}
}

func TestAModelUpToTheProvidersLimitKeepsItsOwnUsageRow(t *testing.T) {
	long := strings.Repeat("m", 200)
	tooLong := strings.Repeat("m", 257)
	entries := []usageEntry{perMessageUsage(t, 1, "p", long, `{"input":1,"output":1}`), perMessageUsage(t, 2, "p", tooLong, `{"input":2,"output":2}`)}
	got := totalsPerProvider(entries, "engine")
	if got[usageKey{provider: "p", model: long}].input == nil || got[usageKey{provider: "p"}].input == nil || len(got) != 2 {
		t.Fatalf("totals = %+v, want the 200-unit model kept and the 257-unit one unknown", got)
	}
}

func TestAgentUsageRemembersWhichCountsSomeMessagesLeftOut(t *testing.T) {
	entries := []usageEntry{
		perMessageUsage(t, 1, "p", "m", `{"input":10,"output":1,"cacheRead":2,"cacheWrite":3}`),
		perMessageUsage(t, 2, "p", "m", `{"input":20,"output":2,"cacheRead":4}`),
		perMessageUsage(t, 3, "q", "m", `{"input":1,"output":1,"cacheRead":1,"cacheWrite":1}`),
	}
	got := totalsPerProvider(entries, "engine")
	mixed, whole := got[usageKey{provider: "p", model: "m"}], got[usageKey{provider: "q", model: "m"}]
	if *mixed.cacheWrite != 3 || mixed.partial != [4]bool{false, false, false, true} {
		t.Fatalf("a count one message left out = %v with gaps %v, want the known 3 and a gap on cache write only", *mixed.cacheWrite, mixed.partial)
	}
	if whole.partial != [4]bool{} {
		t.Fatalf("messages that reported everything = %v", whole.partial)
	}
}

func TestADayWithOneUnreportedTurnKeepsItsGapInTheDailyRow(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {
		json.RawMessage(`{"id":1,"kind":"pi.assistant","model":[{"role":"assistant","provider":"p","model":"m","usage":{"input":10,"output":1,"cacheRead":2,"cacheWrite":3}}]}`),
		json.RawMessage(`{"id":2,"kind":"pi.assistant","model":[{"role":"assistant","provider":"p","model":"m","usage":{"input":20,"output":2,"cacheRead":4}}]}`),
	}}
	p := Principal{Conversation: c.ID, AgentConversation: agent, Workspace: ws, User: owner.id}
	if err := e.svc.recordAgentUsage(context.Background(), e.rt, p, "script"); err != nil {
		t.Fatal(err)
	}
	var write, readPartial, writePartial, inputPartial sql.NullInt64
	if err := e.db.QueryRow(`SELECT cache_write_tokens, cache_read_partial, cache_write_partial, input_partial FROM agent_usage_daily WHERE user_id = ? AND engine = 'p'`, owner.id).
		Scan(&write, &readPartial, &writePartial, &inputPartial); err != nil {
		t.Fatal(err)
	}
	if write.Int64 != 3 || readPartial.Int64 != 0 || writePartial.Int64 != 1 || inputPartial.Int64 != 0 {
		t.Fatalf("daily row: cache write %v, partial read %v write %v input %v, want 3 with only cache write partial", write, readPartial, writePartial, inputPartial)
	}
}
