package cliworker

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func lastOf(t *testing.T, events []Event) *Tokens {
	t.Helper()
	for _, e := range events {
		if e.Type == EventUsage && e.Tokens != nil {
			return e.Last
		}
	}
	t.Fatalf("no usage event with tokens in %+v", events)
	return nil
}

const claudeResult = `{"type":"result","subtype":"success","is_error":false,"result":"ok","usage":{"input_tokens":900,"output_tokens":50,"cache_read_input_tokens":3000,"cache_creation_input_tokens":400}}`

func claudeCall(parent string, usage string) string {
	return `{"type":"assistant","parent_tool_use_id":` + parent + `,"message":{"content":[{"type":"text","text":"x"}],"usage":` + usage + `}}`
}

func TestClaudeCodeReportsTheLastModelCallOfTheTurnNotTheSum(t *testing.T) {
	events := parseLines(t, Claude,
		claudeCall("null", `{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":100,"cache_creation_input_tokens":5}`),
		claudeCall("null", `{"input_tokens":20,"output_tokens":1,"cache_read_input_tokens":200,"cache_creation_input_tokens":6}`),
		claudeCall("null", `{"input_tokens":30,"output_tokens":1,"cache_read_input_tokens":300,"cache_creation_input_tokens":7}`),
		claudeResult,
	)
	if got := lastOf(t, events); got == nil || !reflect.DeepEqual(*got, Tokens{Input: 30, CacheRead: Count(300), CacheWrite: Count(7)}) {
		t.Fatalf("last = %+v, want the third call's 30, 300, 7", got)
	}
	if !reflect.DeepEqual(usageEvent(t, events), Tokens{Input: 900, Output: 50, CacheRead: Count(3000), CacheWrite: Count(400)}) {
		t.Fatalf("the totals must stay the result's: %+v", usageEvent(t, events))
	}
}

func TestClaudeCodeLastCallIgnoresASubagentsCallsAndMessagesWithNoCounts(t *testing.T) {
	events := parseLines(t, Claude,
		claudeCall("null", `{"input_tokens":30,"cache_read_input_tokens":300}`),
		claudeCall(`"toolu_1"`, `{"input_tokens":9000,"cache_read_input_tokens":9000}`),
		claudeCall("null", `{"input_tokens":0,"output_tokens":0}`),
		`{"type":"assistant","message":{"content":[{"type":"text","text":"x"}]}}`,
		claudeResult,
	)
	if got := lastOf(t, events); got == nil || !reflect.DeepEqual(*got, Tokens{Input: 30, CacheRead: Count(300)}) {
		t.Fatalf("last = %+v, want the last call of the main thread, 30 and 300", got)
	}
}

func TestATurnWithNoPerCallFigureHasNoLastCall(t *testing.T) {
	for name, c := range map[string]struct {
		cli   CLI
		lines []string
	}{
		"claude, no counts": {Claude, []string{`{"type":"assistant","message":{"content":[]}}`, claudeResult}},
		"codex":             {Codex, []string{`{"type":"turn.completed","usage":{"input_tokens":11,"cached_input_tokens":3,"output_tokens":2}}`}},
		"grok":              {Grok, []string{claudeCall("null", `{"input_tokens":30}`), claudeResult}},
	} {
		if got := lastOf(t, parseLines(t, c.cli, c.lines...)); got != nil {
			t.Errorf("%s: last = %+v, want none", name, got)
		}
	}
}

func writeRollout(t *testing.T, home, thread string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "11", "19")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-11-19T10-38-01-"+thread+".jsonl"), []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func tokenCount(total, last string) string {
	return `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":` + total + `,"last_token_usage":` + last + `},"rate_limits":null}}`
}

func TestCodexLastCallComesFromTheSessionFilesLastTokenCount(t *testing.T) {
	home, thread := t.TempDir(), "01a1f475-29de-7321-a396-a9604888dacd"
	writeRollout(t, home, thread,
		tokenCount(`{"input_tokens":100,"cached_input_tokens":50,"output_tokens":9}`, `{"input_tokens":100,"cached_input_tokens":50,"output_tokens":9}`),
		`{"type":"response_item","payload":{"type":"message"}}`,
		tokenCount(`{"input_tokens":542844,"cached_input_tokens":463744,"output_tokens":3218}`, `{"input_tokens":91393,"cached_input_tokens":80512,"cache_write_input_tokens":12,"output_tokens":170}`),
		`{"type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":null}}`,
	)
	got := codexLastCall(home, thread)
	if got == nil || !reflect.DeepEqual(*got, Tokens{Input: 91393, CacheRead: Count(80512), CacheWrite: Count(12)}) {
		t.Fatalf("last = %+v, want the last call's 91393, 80512, 12, not the thread's total", got)
	}
	if codexLastCall(home, "other-thread") != nil || codexLastCall(home, "../../etc") != nil {
		t.Error("a last call for a thread without a file")
	}
}

func TestCodexLastCallIsNotReportedWhenTheFileHasNoUsableFigure(t *testing.T) {
	home, thread := t.TempDir(), "01a1f475-29de-7321-a396-a9604888dacd"
	writeRollout(t, home, thread,
		tokenCount(`{}`, `{"input_tokens":-5,"cached_input_tokens":1}`),
		tokenCount(`{}`, `{"input_tokens":0,"cached_input_tokens":0}`),
		`{"type":"event_msg","payload":{"type":"token_count","rate_limits":null}}`,
	)
	if got := codexLastCall(home, thread); got != nil {
		t.Fatalf("last = %+v, want none", got)
	}
}

func TestCodexLastCallFindsTheRolloutUnderARootWithGlobCharacters(t *testing.T) {
	home, thread := filepath.Join(t.TempDir(), "cli[local]"), "01a1f475-29de-7321-a396-a9604888dacd"
	writeRollout(t, home, thread, tokenCount(`{}`, `{"input_tokens":7,"cached_input_tokens":2}`))
	if got := codexLastCall(home, thread); got == nil || !reflect.DeepEqual(*got, Tokens{Input: 7, CacheRead: Count(2)}) {
		t.Fatalf("last = %+v, want 7 and 2", got)
	}
	if got := codexLimitsAfter(home, thread, 0); got != nil {
		t.Fatalf("limits = %+v", got)
	}
}

type failingReader struct {
	data string
	read bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.read {
		return 0, errors.New("read failed")
	}
	r.read = true
	return copy(p, r.data), nil
}

func TestCodexLastCallIsDroppedWhenTheScanFails(t *testing.T) {
	good := tokenCount(`{}`, `{"input_tokens":7,"cached_input_tokens":2}`) + "\n"
	if got := lastCallOf(&failingReader{data: good}); got != nil {
		t.Fatalf("last = %+v, want none after a failed read", got)
	}
	if got := lastCallOf(strings.NewReader(good)); got == nil {
		t.Fatal("a clean read must keep its figure")
	}
}

func TestANodesLastCallFigureIsClampedAndOnlyKeptOnUsage(t *testing.T) {
	g := newGuard(Claude)
	got, err := g.Page(0, page(0, false,
		Event{Type: EventUsage, Last: &Tokens{Input: -4, CacheRead: Count(1 << 60), CacheWrite: Count(7), Output: 99}},
		Event{Type: EventText, Text: "x", Last: &Tokens{Input: 1}},
	))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Tokens{CacheRead: Count(maxTokenCount), CacheWrite: Count(7)}); got[0].Last == nil || !reflect.DeepEqual(*got[0].Last, want) {
		t.Fatalf("last = %+v, want %+v", got[0].Last, want)
	}
	if got[1].Last != nil {
		t.Fatalf("a text event kept a last call: %+v", got[1].Last)
	}
}
