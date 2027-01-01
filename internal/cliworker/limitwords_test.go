package cliworker

import (
	"encoding/json"
	"testing"

	"taskto.ai/taskto/internal/cliworker/clitest/recorded"
)

func TestThePinnedCLIsRefusalsCountAsLimitsWithNoOtherSignal(t *testing.T) {
	for _, cli := range []CLI{Claude, Codex, Grok} {
		turns := recorded.Limits(t, string(cli))
		for _, turn := range turns {
			t.Run(string(cli)+"/"+turn.Case, func(t *testing.T) {
				trail, done := endOfTurn(cli, turn.Lines...)
				if done.Text == "" {
					t.Fatal("the turn did not fail")
				}
				if got := trail.EndedBy(done, cli, false); got != turn.Limited {
					t.Errorf("ended by a limit: %v, want %v, with %q", got, turn.Limited, done.Text)
				}
				if trail.Reported() != turn.Limited {
					t.Errorf("a limit was recorded on the account: %v, want %v", trail.Reported(), turn.Limited)
				}
			})
		}
	}
}

func quoted(text string) string {
	b, _ := json.Marshal(text)
	return string(b)
}

func TestUnrelatedFailuresAreNeverALimitOfTheAccount(t *testing.T) {
	for _, text := range []string{
		"disk usage limit reached on /data",
		"write /data/x: disk quota exceeded",
		"MCP tool search failed: status 429",
		"MCP tool search failed: You've hit your usage limit",
		"tool error: 429 Too Many Requests",
		"required MCP servers failed to initialize: search: unexpected status 429",
		"hook failed: request rejected (429)",
		"the API usage limit setting is invalid",
		"Internal error: {\"message\":\"API error (status 500): internal: disk usage limit reached; status 429 from tool\",\"http_status\":500}",
		"Internal error: {\"message\":\"API error (status 403 Forbidden): permission-denied: no access to this model\",\"http_status\":403}",
		"Internal error: the disk is full, status 429",
	} {
		for _, cli := range []CLI{Claude, Codex, Grok} {
			if saysLimit(cli, text) {
				t.Errorf("%s: %q names a limit", cli, text)
			}
			lines := []string{`{"type":"result","is_error":true,"result":` + quoted(text) + `}`}
			if cli == Codex {
				lines = []string{`{"type":"turn.failed","error":{"message":` + quoted(text) + `}}`}
			}
			if trail, done := endOfTurn(cli, lines...); done.Text != text || trail.Reported() {
				t.Errorf("%s: %q was recorded as a limit, done = %q", cli, text, done.Text)
			}
		}
	}
}

func TestAThrottledRequestCountsOnlyBesideALimitOfTheAccount(t *testing.T) {
	for _, tc := range []struct {
		cli  CLI
		text string
	}{
		{Codex, "exceeded retry limit, last status: 429 Too Many Requests"},
		{Codex, "rate limit exceeded: slow down"},
		{Grok, "Request failed (HTTP 429)."},
		{Grok, "rate_limit: Too many requests"},
	} {
		var trail LimitTrail
		trail.Follow(Event{Type: EventText, Text: "went on"}, tc.cli, "")
		done := Event{Type: EventDone, Status: StatusFailed, Text: tc.text}
		if saysAccountSpent(tc.cli, tc.text) || trail.EndedBy(done, tc.cli, false) {
			t.Errorf("%s: %q counts alone", tc.cli, tc.text)
		}
		if !trail.EndedBy(done, tc.cli, true) {
			t.Errorf("%s: %q does not count beside a stored limit", tc.cli, tc.text)
		}
	}
}
