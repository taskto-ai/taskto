package cliworker

import "regexp"

var endedAtLimit = regexp.MustCompile(`(?i)^\s*(claude (ai )?usage limit reached|usage limit reached|(5-hour|session|weekly|opus|opus weekly|sonnet|sonnet weekly) limit reached|you['’]ve (hit|reached) your [a-z0-9 -]{0,30}limit|(you['’]re )?out of usage credits)\b`)

func (e Event) EndedAtLimit() bool {
	return e.Type == EventDone && e.Status == StatusFailed && endedAtLimit.MatchString(e.Text)
}
