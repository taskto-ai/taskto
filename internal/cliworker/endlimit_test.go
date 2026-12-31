package cliworker

import "testing"

func TestATurnEndedAtALimitOnlyWhenItsLastMessageSaysSo(t *testing.T) {
	for text, want := range map[string]bool{
		"You've hit your limit · resets 3pm (Europe/Lisbon)":              true,
		"You’ve hit your session limit · resets 3pm":                      true,
		"You've reached your Opus weekly limit":                           true,
		"Claude AI usage limit reached|1764600000":                        true,
		"5-hour limit reached ∙ resets 3pm":                               true,
		"You're out of usage credits":                                     true,
		"You've hit your usage limit. Upgrade to Pro or try again later.": true,
		"unrelated disk failure":                                          false,
		"disk usage limit reached on /data":                               false,
		"the build failed: you've hit your limit of open files":           false,
		"unrelated disk failure\nYou've hit your limit":                   false,
		"API Error: rate limit reached":                                   false,
		"limit reached":                                                   false,
		"":                                                                false,
	} {
		if got := (Event{Type: EventDone, Status: StatusFailed, Text: text}).EndedAtLimit(); got != want {
			t.Errorf("%q = %v", text, got)
		}
		for _, other := range []Status{StatusOK, StatusStopped, StatusLoginRequired} {
			if (Event{Type: EventDone, Status: other, Text: text}).EndedAtLimit() {
				t.Errorf("%q counts with the status %s", text, other)
			}
		}
	}
}
