package nodejobs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAFittedTailKeepsTheEndWithinTheBudget(t *testing.T) {
	info := Info{ID: newID(), Conversation: 1, Status: Exited, Started: 1, Ended: 2, Tail: strings.Repeat("<", TailMax-5) + "tail\n"}
	for _, budget := range []int{400, 2000, 8000, 32 << 10} {
		got := info.Fit(budget)
		raw, err := json.Marshal(got)
		if err != nil || len(raw) > budget || !strings.HasSuffix(got.Tail, "tail\n") {
			t.Fatalf("budget %d: %d bytes, err %v, tail of %d", budget, len(raw), err, len(got.Tail))
		}
	}
	if got := info.Fit(32 << 10); len(got.Tail) >= len(info.Tail) {
		t.Fatalf("a tail of %d bytes escapes past the budget and was not cut", len(got.Tail))
	}
	small := Info{ID: info.ID, Conversation: 1, Status: Exited, Started: 1, Ended: 2, Tail: "short\n"}
	if got := small.Fit(32 << 10); got.Tail != "short\n" {
		t.Fatalf("a small tail was changed: %q", got.Tail)
	}
}
