package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"
)

const (
	maxMetricCount   = int64(1) << 40
	maxMetricTime    = int64(1) << 47
	maxLookbackPages = 3
)

type CallUsage struct {
	InputTokens      int64 `json:"input_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

type TurnMetrics struct {
	FirstEntry       int64      `json:"first_entry"`
	LastEntry        int64      `json:"last_entry"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
	DurationMS       *int64     `json:"duration_ms,omitempty"`
	InputTokens      int64      `json:"input_tokens"`
	OutputTokens     int64      `json:"output_tokens"`
	CacheReadTokens  int64      `json:"cache_read_tokens"`
	CacheWriteTokens int64      `json:"cache_write_tokens"`
	LastCall         *CallUsage `json:"last_call,omitempty"`
}

type EntriesPage struct {
	Entries []json.RawMessage `json:"entries" apitypes:"json,nonnull"`
	Before  *int64            `json:"before,omitempty"`
	Turns   []TurnMetrics     `json:"turns" apitypes:"nonnull"`
}

type metricUsage struct {
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
	CacheRead  json.RawMessage `json:"cacheRead"`
	CacheWrite json.RawMessage `json:"cacheWrite"`
}

type metricMessage struct {
	Role       string          `json:"role"`
	ToolName   string          `json:"toolName"`
	ToolCallID string          `json:"toolCallId"`
	StopReason string          `json:"stopReason"`
	Content    json.RawMessage `json:"content"`
	Timestamp  json.RawMessage `json:"timestamp"`
	Duration   json.RawMessage `json:"durationMs"`
	Usage      json.RawMessage `json:"usage"`
	Details    json.RawMessage `json:"details"`
}

type metricEntry struct {
	Kind  string          `json:"kind"`
	ID    int64           `json:"id"`
	Model json.RawMessage `json:"model"`
}

type metricPage struct {
	Entries []json.RawMessage `json:"entries"`
	Before  *int64            `json:"before"`
}

type counts struct{ input, output, cacheRead, cacheWrite int64 }

func (c counts) plus(o counts) counts {
	return counts{add(c.input, o.input), add(c.output, o.output), add(c.cacheRead, o.cacheRead), add(c.cacheWrite, o.cacheWrite)}
}

func add(a, b int64) int64 { return min(a+b, maxMetricCount) }

func number(raw json.RawMessage) (float64, bool) {
	var n float64
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

func count(raw json.RawMessage) (int64, bool) {
	n, ok := number(raw)
	if !ok || n < 0 || n > float64(maxMetricCount) || n != math.Trunc(n) {
		return 0, false
	}
	return int64(n), true
}

func millis(raw json.RawMessage) (int64, bool) {
	n, ok := number(raw)
	if !ok || n <= 0 || n > float64(maxMetricTime) {
		return 0, false
	}
	return int64(n), true
}

func usageCounts(raw json.RawMessage) (counts, bool) {
	var u metricUsage
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return counts{}, false
	}
	var c counts
	var ok [4]bool
	c.input, ok[0] = count(u.Input)
	c.output, ok[1] = count(u.Output)
	c.cacheRead, ok[2] = count(u.CacheRead)
	c.cacheWrite, ok[3] = count(u.CacheWrite)
	return c, ok[0] && ok[1] && ok[2] && ok[3]
}

func callUsage(raw json.RawMessage) *CallUsage {
	var u metricUsage
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return nil
	}
	input, okInput := count(u.Input)
	read, okRead := count(u.CacheRead)
	write, okWrite := count(u.CacheWrite)
	if !okInput || !okRead || !okWrite || add(add(input, read), write) == 0 {
		return nil
	}
	return &CallUsage{InputTokens: input, CacheReadTokens: read, CacheWriteTokens: write}
}

func cliLastCall(details json.RawMessage) *CallUsage {
	var d struct {
		Usage struct {
			Last json.RawMessage `json:"last"`
		} `json:"usage"`
	}
	if len(details) == 0 || json.Unmarshal(details, &d) != nil {
		return nil
	}
	return callUsage(d.Usage.Last)
}

func cliUsage(details json.RawMessage) (counts, bool) {
	var d struct {
		Usage json.RawMessage `json:"usage"`
	}
	if len(details) == 0 || json.Unmarshal(details, &d) != nil {
		return counts{}, false
	}
	return usageCounts(d.Usage)
}

func cliCallIDs(content json.RawMessage) []string {
	var parts []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return nil
	}
	var ids []string
	for _, p := range parts {
		if p.Type == "toolCall" && p.Name == cliTool && p.ID != "" {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

type metricTurn struct {
	first, last int64
	headless    bool
	started     int64
	ended       int64
	answered    bool
	finished    bool
	endKnown    bool
	assistant   counts
	cli         counts
	hasCLI      bool
	piLast      *CallUsage
	cliLast     *CallUsage
	calls       map[string]bool
	paired      map[string]bool
}

func (t *metricTurn) metrics() TurnMetrics {
	out := TurnMetrics{FirstEntry: t.first, LastEntry: t.last}
	used, last := t.assistant, t.piLast
	if t.hasCLI {
		used, last = t.cli, t.cliLast
	}
	out.LastCall = last
	out.InputTokens, out.OutputTokens, out.CacheReadTokens, out.CacheWriteTokens = used.input, used.output, used.cacheRead, used.cacheWrite
	if t.started > 0 {
		at := time.UnixMilli(t.started).UTC()
		out.StartedAt = &at
	}
	if t.endKnown && t.ended > 0 {
		at := time.UnixMilli(t.ended).UTC()
		out.EndedAt = &at
	}
	if t.endKnown && t.started > 0 && t.ended >= t.started {
		d := t.ended - t.started
		out.DurationMS = &d
	}
	return out
}

func (t *metricTurn) see(entry int64, m metricMessage) {
	switch m.Role {
	case "assistant":
		t.answered = true
		t.last = entry
		t.finished = m.StopReason != "" && m.StopReason != "toolUse"
		for _, id := range cliCallIDs(m.Content) {
			t.calls[id] = true
		}
		if u, ok := usageCounts(m.Usage); ok {
			t.assistant = t.assistant.plus(u)
			if last := callUsage(m.Usage); last != nil {
				t.piLast = last
			}
		}
		at, stamped := millis(m.Timestamp)
		wait, timed := count(m.Duration)
		t.endKnown = stamped && timed
		if t.endKnown {
			t.ended = max(t.ended, min(at+wait, maxMetricTime))
		}
	case "toolResult":
		t.answered = true
		t.last = entry
		t.finished = false
		if m.ToolName == cliTool && t.calls[m.ToolCallID] && !t.paired[m.ToolCallID] {
			t.paired[m.ToolCallID] = true
			t.hasCLI = true
			t.cliLast = cliLastCall(m.Details)
			if u, ok := cliUsage(m.Details); ok {
				t.cli = t.cli.plus(u)
			}
		}
		at, stamped := millis(m.Timestamp)
		t.endKnown = stamped
		if stamped {
			t.ended = max(t.ended, at)
		}
	}
}

type tailMode int

const (
	tailSkipped tailMode = iota
	tailClosed
	tailLive
)

func turnsOf(entries []json.RawMessage, from int64, tail tailMode) []TurnMetrics {
	var out []TurnMetrics
	var cur *metricTurn
	flush := func(closed bool) {
		if cur != nil && closed && !cur.headless && cur.answered && cur.last >= from {
			out = append(out, cur.metrics())
		}
		cur = nil
	}
	fresh := func(id int64, headless bool) *metricTurn {
		return &metricTurn{first: id, last: id, headless: headless, calls: map[string]bool{}, paired: map[string]bool{}}
	}
	for _, raw := range entries {
		var e metricEntry
		var msgs []metricMessage
		if json.Unmarshal(raw, &e) != nil || e.Kind == "taskto.copy" || json.Unmarshal(e.Model, &msgs) != nil {
			continue
		}
		for _, m := range msgs {
			if m.Role == "user" {
				flush(true)
				cur = fresh(e.ID, false)
				if at, ok := millis(m.Timestamp); ok {
					cur.started = at
				}
				continue
			}
			if cur == nil {
				cur = fresh(e.ID, true)
			}
			cur.see(e.ID, m)
		}
	}
	switch tail {
	case tailClosed:
		flush(true)
	case tailLive:
		flush(cur != nil && cur.finished)
	}
	return out
}

func startsWithUser(raw json.RawMessage) (known, user bool) {
	var e metricEntry
	var msgs []metricMessage
	if json.Unmarshal(raw, &e) != nil || json.Unmarshal(e.Model, &msgs) != nil || len(msgs) == 0 {
		return false, false
	}
	return true, msgs[0].Role == "user"
}

func (s *Service) pageTurns(ctx context.Context, rt Runtime, agentID int64, raw []byte, before int64) []TurnMetrics {
	var page metricPage
	if json.Unmarshal(raw, &page) != nil || len(page.Entries) == 0 {
		return []TurnMetrics{}
	}
	var first metricEntry
	if json.Unmarshal(page.Entries[0], &first) != nil {
		return []TurnMetrics{}
	}
	entries := page.Entries
	more := page.Before != nil
	for pages := 0; pages < maxLookbackPages && more && !beginsWithUser(entries); pages++ {
		older, err := s.olderEntries(ctx, rt, agentID, entries)
		if err != nil || len(older.Entries) == 0 {
			break
		}
		entries = append(older.Entries, entries...)
		more = older.Before != nil
	}
	tail := tailLive
	if before > 0 {
		tail = s.tailBefore(ctx, rt, agentID, before)
	}
	return turnsOf(entries, first.ID, tail)
}

func beginsWithUser(entries []json.RawMessage) bool {
	for _, raw := range entries {
		if known, user := startsWithUser(raw); known {
			return user
		}
	}
	return false
}

func (s *Service) olderEntries(ctx context.Context, rt Runtime, agentID int64, entries []json.RawMessage) (metricPage, error) {
	var oldest metricEntry
	if err := json.Unmarshal(entries[0], &oldest); err != nil {
		return metricPage{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	raw, err := rt.Entries(callCtx, agentID, oldest.ID, maxPageEntries)
	if err != nil {
		return metricPage{}, err
	}
	var older metricPage
	if err := json.Unmarshal(raw, &older); err != nil {
		return metricPage{}, err
	}
	last := int64(0)
	for _, item := range older.Entries {
		var e metricEntry
		if json.Unmarshal(item, &e) != nil || e.ID <= last || e.ID >= oldest.ID {
			return metricPage{}, errors.New("the agent runtime's entries did not move back")
		}
		last = e.ID
	}
	return older, nil
}

func (s *Service) tailBefore(ctx context.Context, rt Runtime, agentID, before int64) tailMode {
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	raw, err := rt.Entries(callCtx, agentID, before+1, 1)
	if err != nil {
		return tailSkipped
	}
	var page metricPage
	if json.Unmarshal(raw, &page) != nil || len(page.Entries) != 1 {
		return tailSkipped
	}
	var e metricEntry
	if json.Unmarshal(page.Entries[0], &e) != nil || e.ID != before {
		return tailSkipped
	}
	if known, user := startsWithUser(page.Entries[0]); known {
		if user {
			return tailClosed
		}
		return tailSkipped
	}
	if len(e.Model) == 0 || string(e.Model) == "null" {
		return tailLive
	}
	return tailSkipped
}

func withTurns(raw []byte, turns []TurnMetrics) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if turns == nil {
		turns = []TurnMetrics{}
	}
	encoded, err := json.Marshal(turns)
	if err != nil {
		return nil, err
	}
	doc["turns"] = encoded
	return json.Marshal(doc)
}
