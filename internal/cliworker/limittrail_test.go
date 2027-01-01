package cliworker

import "testing"

func endOfTurn(cli CLI, lines ...string) (*LimitTrail, Event) {
	trail := &LimitTrail{}
	p := newParser(cli, func(e Event) { trail.Follow(e, cli, "default") })
	for _, line := range lines {
		p.line([]byte(line))
	}
	return trail, Event{Type: EventDone, Status: StatusFailed, Text: p.failed}
}

func TestALimitEndsATurnOnlyWhenNothingWasDoneSinceOrTheEndNamesIt(t *testing.T) {
	const (
		rejected = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour"}}`
		text     = `{"type":"assistant","message":{"content":[{"type":"text","text":"went on"}]}}`
		tool     = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`
		result   = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`
		refused  = `{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"Come back at 3pm"}]}}`
		unknown  = `{"type":"result","is_error":true,"result":"Come back at 3pm"}`
		disk     = `{"type":"result","is_error":true,"result":"unrelated disk failure"}`
	)
	for name, tc := range map[string]struct {
		cli   CLI
		lines []string
		want  bool
	}{
		"no limit reported":                       {Claude, []string{text, disk}, false},
		"unknown words right after the report":    {Claude, []string{text, rejected, unknown}, true},
		"text after the report":                   {Claude, []string{rejected, text, disk}, false},
		"a tool started after the report":         {Claude, []string{rejected, tool, result, disk}, false},
		"a tool that only ended after the report": {Claude, []string{tool, rejected, result, unknown}, true},
		"a later refusal in unknown words":        {Claude, []string{rejected, text, refused, unknown}, true},
		"work after the refused request":          {Claude, []string{refused, text, disk}, false},
		"a refused status after work":             {Claude, []string{rejected, text, `{"type":"result","is_error":true,"result":"API Error: Request rejected (429) · slow down"}`}, true},
		"grok's own words":                        {Grok, []string{text, `{"type":"result","is_error":true,"errors":["You’ve hit your team’s API rate limit. Ask a team admin to purchase more credits"]}`}, true},
		"codex's own words":                       {Codex, []string{`{"type":"turn.failed","error":{"message":"You’ve hit your usage limit for GPT. Switch to another model now"}}`}, true},
	} {
		trail, done := endOfTurn(tc.cli, tc.lines...)
		if got := trail.EndedBy(done, tc.cli, false); got != tc.want {
			t.Errorf("%s: %v with %q", name, got, done.Text)
		}
	}
}

func TestAStandingLimitEndsATurnOnlyWhenTheEndNamesItAfterWork(t *testing.T) {
	full := 100.0
	for _, tc := range []struct {
		cli  CLI
		text string
		want bool
	}{
		{Codex, "Your workspace is out of credits. Add credits to continue.", true},
		{Codex, "Error running remote compact task: You’ve hit your usage limit.", true},
		{Codex, "Error running remote compact task: Your workspace is out of credits.", true},
		{Grok, "MCP tool failed: team has used all available credits or reached its monthly spending limit", false},
		{Codex, "You hit your spend cap set in your workspace. Increase your spend cap", true},
		{Codex, "Quota exceeded. Check your plan and billing details.", true},
		{Codex, "exceeded retry limit, last status: 429 Too Many Requests", true},
		{Grok, "You've hit the credit limit for your plan.", true},
		{Grok, "out of credits or over your spending limit. Add credits and retry.", true},
		{Claude, "API Error: 429 {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\"}}", true},
		{Claude, "You're out of extra usage · resets 3pm", true},
		{Claude, "Your org is out of usage · resets 3pm", true},
		{Codex, "unrelated disk failure", false},
		{Codex, "write /data/x: disk quota exceeded", false},
		{Codex, "disk usage limit reached on /data", false},
		{Codex, "MCP tool search failed: status 429", false},
		{Claude, "API Error: 500 disk usage limit reached; status 429 from tool", false},
		{Claude, "API Error: Server is temporarily limiting requests (not your usage limit)", false},
		{Codex, "the test failed after 429 seconds", false},
		{Codex, "the build ran out of memory; the server was out of credits for the last deploy", false},
	} {
		cli, text, want := tc.cli, tc.text, tc.want
		done := Event{Type: EventDone, Status: StatusFailed, Text: text}
		var stored, window LimitTrail
		stored.Follow(Event{Type: EventText, Text: "went on"}, cli, "")
		window.Follow(Event{Type: EventText, Text: "went on"}, cli, "")
		window.Follow(Event{Type: EventUsage, Limits: []Limit{{Window: "primary", UsedPercent: &full}}}, cli, "")
		if got := stored.EndedBy(done, cli, true); got != want {
			t.Errorf("a stored limit, %q: %v", text, got)
		}
		if got := window.EndedBy(done, cli, false); got != want {
			t.Errorf("a full window, %q: %v", text, got)
		}
		if stored.EndedBy(done, cli, false) {
			t.Errorf("no limit at all, %q", text)
		}
	}
}

func TestAnAntigravityTurnEndsAtALimitOnlyWhenItWasRefusedForIt(t *testing.T) {
	var trail LimitTrail
	trail.Follow(Event{Type: EventUsage, Limits: []Limit{{Window: "weekly", Status: "rejected"}}}, Antigravity, "")
	done := Event{Type: EventDone, Status: StatusFailed, Text: "Antigravity's reply could not be read"}
	if trail.EndedBy(done, Antigravity, false) {
		t.Error("another model's full window ended the turn")
	}
	done.Limited = true
	if !trail.EndedBy(done, Antigravity, false) {
		t.Error("a turn refused for its limit does not count")
	}
}
