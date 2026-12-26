package nodeactivity

import (
	"strings"
	"testing"
)

func TestARefusalIsALineOfItsOwnThatAnOlderAppOnlyLogs(t *testing.T) {
	for _, refusal := range append([]Refusal{RefusesNothing}, Refusals...) {
		line := strings.TrimSuffix(string(refusal.Line()), "\n")
		if got, found := ParseRefusal(line); !found || got != refusal {
			t.Errorf("%q was read as %q, %v", line, got, found)
		}
		if _, found := Parse(line); found {
			t.Errorf("%q is read as a report", line)
		}
	}
}

func TestAReasonOfANewerNodeIsStillARefusal(t *testing.T) {
	if got, found := ParseRefusal(refusalPrefix + "something_new"); !found || got != RefusesOther {
		t.Errorf("%q %v", got, found)
	}
	for _, line := range []string{"", "taskto-refuses-work", refusalPrefix, refusalPrefix + "sudo needs no password", refusalPrefix + "UAC", refusalPrefix + strings.Repeat("a", 17), "x " + refusalPrefix + "uac"} {
		if got, found := ParseRefusal(line); found {
			t.Errorf("%q was read as %q", line, got)
		}
	}
}
