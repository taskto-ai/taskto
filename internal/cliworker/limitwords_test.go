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
		"MCP tool failed: team has used all available credits or reached its monthly spending limit",
		"MCP tool failed: Error running remote compact task: You've hit your usage limit",
		"Error running remote compact task: MCP tool search failed: status 429",
		"tool error:\nYou've hit your session limit",
		"API error (status 500): Your team has used all available credits or reached its monthly spending limit",
		`Internal error: {"http_status":500,"message":"Your team has used all available credits or reached its monthly spending limit"}`,
		`Internal error: {"http_status":403,"message":"MCP tool failed: team has used all available credits or reached its monthly spending limit"}`,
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

func TestCodexRecognisesLimitsDuringRemoteCompaction(t *testing.T) {
	for _, reason := range []string{"You’ve hit your usage limit.", "Your workspace is out of credits."} {
		msg := "Error running remote compact task: " + reason
		trail, done := endOfTurn(Codex,
			`{"type":"item.completed","item":{"type":"agent_message","text":"went on"}}`,
			`{"type":"turn.failed","error":{"message":`+quoted(msg)+`}}`)
		if !trail.Reported() || !trail.EndedBy(done, Codex, false) || done.Text != msg {
			t.Errorf("missed compact failure %q", msg)
		}
		if done.EndedAtLimit() || saysLimit(Claude, msg) || saysLimit(Grok, msg) {
			t.Errorf("compact failure %q should only count for an ordinary Codex chat", msg)
		}
	}
}

func TestEachResultErrorHasItsOwnStart(t *testing.T) {
	trail, done := endOfTurn(Claude, `{"type":"result","is_error":true,"result":"failed","errors":["diagnostic","You've hit your session limit"]}`)
	if !trail.Reported() || !trail.EndedBy(done, Claude, false) || done.Text != "failed\ndiagnostic\nYou've hit your session limit" {
		t.Errorf("missed a separate limit message or changed the failure: %q", done.Text)
	}
	if done.EndedAtLimit() {
		t.Error("a later message should not trigger unattended continuation")
	}
}
