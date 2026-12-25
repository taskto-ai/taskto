package inbound

import (
	"testing"
	"time"
)

func TestWhichMessagesATargetGets(t *testing.T) {
	approved := time.Date(2030, 3, 1, 12, 0, 0, 500e6, time.UTC)
	before, sameSecond := approved.Add(-time.Second), approved.Truncate(time.Second)
	target := Target{Approval: 5, ApprovedSince: approved}
	for name, c := range map[string]struct {
		message Message
		want    bool
	}{
		"a webhook's":                                   {Message{}, true},
		"stored without numbers, before":                {Message{ArrivedAt: before}, false},
		"stored without numbers, in the same second":    {Message{ArrivedAt: sameSecond}, true},
		"covered, dated before":                         {Message{ArrivedAt: before, CoveredApproval: 5, NewestApproval: 7}, true},
		"covered, with no date":                         {Message{CoveredApproval: 5, NewestApproval: 5}, true},
		"not covered, before":                           {Message{ArrivedAt: before, CoveredApproval: 4, NewestApproval: 5}, false},
		"not covered, in the same second":               {Message{ArrivedAt: sameSecond, CoveredApproval: 4, NewestApproval: 5}, true},
		"not covered, with no date":                     {Message{CoveredApproval: 4, NewestApproval: 5}, false},
		"stored before the approval, whatever its date": {Message{ArrivedAt: approved.Add(time.Hour), CoveredApproval: 4, NewestApproval: 4}, false},
	} {
		if got := target.Gets(c.message); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
