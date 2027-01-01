package cliworker

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

var (
	planSpent = regexp.MustCompile(`(?i)^((api )?error:?\s+)?(you['’]ve (hit|reached) (your|the) [a-z0-9 '’-]{0,40}(limit|spend(ing)? cap)|((you['’]re|your (org|organization|workspace) is) )?out of (usage credits|extra usage|usage|credits))\b`)

	accountSpent = map[CLI]*regexp.Regexp{
		Claude: regexp.MustCompile(`(?i)^(credit balance is too low|api error: (402|400 you have reached your specified api usage limits))\b`),
		Codex:  regexp.MustCompile(`(?i)^(you hit your spend cap|quota exceeded\. check your plan|the usage limit has been reached|rate limit reached|unexpected status 402)\b`),
		Grok:   regexp.MustCompile(`(?i)^(usage balance exhausted|insufficient_quota:|subscription:free-usage-exhausted\b)`),
	}

	requestThrottled = map[CLI]*regexp.Regexp{
		Claude: regexp.MustCompile(`(?i)^api error: (429\b|request rejected \(429\))`),
		Codex:  regexp.MustCompile(`(?i)^(exceeded retry limit, last status: 429|unexpected status 429|rate limit exceeded)\b`),
		Grok:   regexp.MustCompile(`(?i)^(request failed \(http 429\)|(rate[-_]limit(ed|_error|_exceeded)?|resource[-_]exhausted):)`),
	}

	grokTeamSpent = regexp.MustCompile(`(?i)^(api error \(status 403( forbidden)?\): )?(permission-denied: )?(your )?team has used all available credits or reached its monthly spending limit\b`)
	serverBusy    = regexp.MustCompile(`(?i)^api error: server is temporarily limiting requests \(not your usage limit\)`)
)

func saysAccountSpent(cli CLI, text string) bool {
	text, status := providerRefusal(cli, text)
	if cli == Grok && status == http.StatusForbidden && grokTeamSpent.MatchString(text) {
		return true
	}
	return status == http.StatusPaymentRequired || endedAtLimit.MatchString(text) || planSpent.MatchString(text) || matches(accountSpent[cli], text)
}

func saysLimit(cli CLI, text string) bool {
	if saysAccountSpent(cli, text) {
		return true
	}
	text, status := providerRefusal(cli, text)
	return status == http.StatusTooManyRequests || matches(requestThrottled[cli], text)
}

func matches(words *regexp.Regexp, text string) bool { return words != nil && words.MatchString(text) }

func providerRefusal(cli CLI, text string) (string, int) {
	text = strings.TrimSpace(text)
	if cli == Codex {
		return strings.TrimPrefix(text, "Error running remote compact task: "), 0
	}
	wrapped, ok := strings.CutPrefix(text, "Internal error: ")
	if cli != Grok || !ok {
		return text, 0
	}
	var refusal struct {
		Message string `json:"message"`
		Status  int    `json:"http_status"`
	}
	if json.NewDecoder(strings.NewReader(wrapped)).Decode(&refusal) != nil {
		return text, 0
	}
	return refusal.Message, refusal.Status
}
