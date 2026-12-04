package opencodeacp

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func tool(id, kind, status string) ToolCall { return ToolCall{ID: id, ToolKind: kind, Status: status} }

func approved(t *testing.T, w *watch, id, kind, rpc string, scanned int64) {
	t.Helper()
	seq, asked, err := w.ask(tool(id, kind, ""), rpc)
	if err != nil || !asked {
		t.Fatalf("ask %s: asked %v, %v", id, asked, err)
	}
	w.answered(seq, true, scanned)
}

func wantBypass(t *testing.T, err error, what string) {
	t.Helper()
	if !errors.Is(err, ErrApprovalBypass) {
		t.Fatalf("%s: error = %v, want a bypass", what, err)
	}
}

func TestACallsKindIsFixedOnce(t *testing.T) {
	w := newWatch(true)
	if err := w.update(tool("a", "read", "pending"), 1); err != nil {
		t.Fatal(err)
	}
	_, _, err := w.ask(tool("a", "execute", ""), "s1")
	wantBypass(t, err, "a request naming another kind than the update")

	w = newWatch(true)
	if err := w.update(tool("b", "execute", "pending"), 1); err != nil {
		t.Fatal(err)
	}
	wantBypass(t, w.update(tool("b", "edit", "in_progress"), 2), "an update naming another kind")

	w = newWatch(true)
	approved(t, w, "c", "fetch", "s1", 1)
	wantBypass(t, w.update(tool("c", "execute", "completed"), 3), "a completion naming another kind")

	w = newWatch(true)
	for _, kind := range []string{"read", "search", "think", "other"} {
		if err := w.update(tool("d", kind, "pending"), 1); err != nil {
			t.Fatalf("two unwatched names are not a change of kind: %v", err)
		}
	}
}

func TestARequestFixesTheKindOfAnUnnamedCall(t *testing.T) {
	w := newWatch(true)
	approved(t, w, "a", "execute", "s1", 1)
	if err := w.update(tool("a", "", "completed"), 2); err != nil {
		t.Fatalf("approved completion naming no kind: %v", err)
	}
	w = newWatch(true)
	seq, _, _ := w.ask(tool("b", "execute", ""), "s1")
	w.answered(seq, false, 1)
	wantBypass(t, w.update(tool("b", "", "completed"), 2), "a denied request's call completing")
}

func TestACallWithNoKindIsNeverAsked(t *testing.T) {
	w := newWatch(true)
	_, asked, err := w.ask(tool("a", "", ""), "s1")
	if err != nil || asked {
		t.Fatalf("asked = %v, %v", asked, err)
	}
	wantBypass(t, w.update(tool("a", "execute", "completed"), 2), "a call whose question was cancelled")
}

func TestAnEarlierAnswerDoesNotCoverALaterQuestion(t *testing.T) {
	w := newWatch(true)
	approved(t, w, "a", "execute", "s1", 1)
	if _, _, err := w.ask(tool("a", "execute", ""), "s2"); err != nil {
		t.Fatal(err)
	}
	wantBypass(t, w.update(tool("a", "", "completed"), 5), "a completion with a second question open")

	for _, tc := range []struct {
		name         string
		first, later bool
		passes       bool
	}{{"allow then deny", true, false, false}, {"deny then allow", false, true, false}, {"allow then allow", true, true, true}} {
		w = newWatch(true)
		s1, _, _ := w.ask(tool("a", "execute", ""), "s1")
		s2, _, _ := w.ask(tool("a", "execute", ""), "s2")
		w.answered(s1, tc.first, 1)
		w.answered(s2, tc.later, 2)
		err := w.update(tool("a", "", "completed"), 5)
		if tc.passes != (err == nil) {
			t.Fatalf("%s: error = %v", tc.name, err)
		}
	}
}

func TestAnApprovalIsNotSpentByAnotherCallOrHeldUpByAnUnrelatedQuestion(t *testing.T) {
	w := newWatch(true)
	approved(t, w, "a", "execute", "s1", 1)
	if _, _, err := w.ask(tool("b", "execute", ""), "s2"); err != nil {
		t.Fatal(err)
	}
	if err := w.update(tool("a", "", "completed"), 5); err != nil {
		t.Fatalf("an approved call with an unrelated question open: %v", err)
	}
	wantBypass(t, w.update(tool("b", "", "completed"), 6), "a call completing on another call's approval")
}

func TestOneApprovalAllowsOneCompletion(t *testing.T) {
	w := newWatch(true)
	approved(t, w, "a", "execute", "s1", 1)
	approved(t, w, "a", "execute", "s2", 2)
	if err := w.update(tool("a", "", "completed"), 5); err != nil {
		t.Fatal(err)
	}
	wantBypass(t, w.update(tool("a", "", "completed"), 6), "a second completion on two spent approvals")

	w = newWatch(true)
	approved(t, w, "b", "execute", "s1", 1)
	if err := w.update(tool("b", "", "failed"), 2); err != nil {
		t.Fatal(err)
	}
	wantBypass(t, w.update(tool("b", "", "completed"), 3), "a completion after a failure")
}

func TestAnAnswerFromBeforeAFailureDoesNotApproveALaterCompletion(t *testing.T) {
	w := newWatch(true)
	seq, _, _ := w.ask(tool("a", "execute", ""), "s1")
	if err := w.update(tool("a", "", "failed"), 2); err != nil {
		t.Fatal(err)
	}
	w.answered(seq, true, 3)
	wantBypass(t, w.update(tool("a", "", "completed"), 5), "a completion on an answer from before the failure")
	approved(t, w, "a", "", "s2", 6)
	if err := w.update(tool("a", "", "completed"), 8); err != nil {
		t.Fatalf("a completion on a fresh question: %v", err)
	}
}

func TestACompletionScannedBeforeTheReplyWasWrittenIsNotCovered(t *testing.T) {
	w := newWatch(true)
	approved(t, w, "a", "execute", "s1", 10)
	wantBypass(t, w.update(tool("a", "", "completed"), 10), "a completion scanned as the reply's write returned")

	w = newWatch(true)
	approved(t, w, "a", "execute", "s1", 10)
	if err := w.update(tool("a", "", "completed"), 11); err != nil {
		t.Fatalf("a completion scanned after the write: %v", err)
	}
}

func TestAReusedJSONRPCIDNeverReachesAnotherRequest(t *testing.T) {
	w := newWatch(true)
	first, _, _ := w.ask(tool("a", "execute", ""), "s1")
	if !w.holds("s1") || w.holds("n1") {
		t.Fatal("an open question must reserve its own id form only")
	}
	w.answered(first, true, 1)
	if w.holds("s1") {
		t.Fatal("an id is free again once its reply is written")
	}
	if err := w.update(tool("a", "", "completed"), 3); err != nil {
		t.Fatal(err)
	}
	second, _, _ := w.ask(tool("a", "execute", ""), "s1")
	if second == first {
		t.Fatal("a reused id got the old sequence")
	}
	w.answered(first, true, 4)
	wantBypass(t, w.update(tool("a", "", "completed"), 5), "a late answer for the first question")
	w = newWatch(true)
	one, _, _ := w.ask(tool("a", "execute", ""), "s1")
	two, _, _ := w.ask(tool("a", "execute", ""), "s2")
	w.answered(one, true, 1)
	w.answered(one, true, 1)
	wantBypass(t, w.update(tool("a", "", "completed"), 5), "a repeated answer for one question")
	w.answered(two, true, 2)
	if err := w.update(tool("a", "", "completed"), 7); err != nil {
		t.Fatalf("a completion once both of its questions were answered: %v", err)
	}
}

func TestJSONRPCIDForms(t *testing.T) {
	for raw, ok := range map[string]bool{
		`"a"`: true, `0`: true, `17`: true, `"A"`: true,
		`null`: false, `1.5`: false, `-1`: false, `01`: false, `true`: false, `[]`: false, `{}`: false, `""x`: false,
		`"` + strings.Repeat("a", 70) + `"`: false,
	} {
		if _, got := idKey(json.RawMessage(raw)); got != ok {
			t.Errorf("%s: accepted = %v", raw, got)
		}
	}
	a, _ := idKey(json.RawMessage(`"1"`))
	b, _ := idKey(json.RawMessage(`1`))
	c, _ := idKey(json.RawMessage(`"A"`))
	d, _ := idKey(json.RawMessage(`"A"`))
	if a == b || c != d {
		t.Fatalf("keys: %q %q %q %q", a, b, c, d)
	}
}

func TestOnlyTheClosedKindsAreWatchedAndNoPeerStringIsKept(t *testing.T) {
	w := newWatch(true)
	for _, kind := range []string{"read", "search", "think", "other", "switch_mode", "", "made-up"} {
		if err := w.update(tool("u-"+kind, kind, "completed"), 1); err != nil {
			t.Fatalf("kind %q: %v", kind, err)
		}
	}
	for _, kind := range []string{"execute", "edit", "delete", "move", "fetch"} {
		wantBypass(t, w.update(tool("w-"+kind, kind, "completed"), 1), "an unapproved "+kind)
	}
	if err := w.update(tool("big", strings.Repeat("k", 1<<20), "pending"), 1); err != nil {
		t.Fatal(err)
	}
	if got := w.calls["big"].kind; got != "other" {
		t.Fatalf("kept kind = %.20q", got)
	}
}

func TestACompletionWithNoCallIDAndAWatchedKindIsABypass(t *testing.T) {
	w := newWatch(true)
	wantBypass(t, w.update(tool("", "execute", "completed"), 1), "an unidentified mutating completion")
	if err := w.update(tool("", "read", "completed"), 2); err != nil {
		t.Fatal(err)
	}
}

func TestTheLimitsFailClosed(t *testing.T) {
	w := newWatch(true)
	for i := range maxCalls {
		approved(t, w, "c"+strconv.Itoa(i), "read", "s"+strconv.Itoa(i), 1)
	}
	_, _, err := w.ask(tool("one-more", "read", ""), "x")
	wantBypass(t, err, "the call after the limit")
	wantBypass(t, w.update(tool("another", "read", "pending"), 1), "an update for a call after the limit")

	w = newWatch(true)
	wantBypass(t, w.update(tool(strings.Repeat("i", maxCallID+1), "read", "pending"), 1), "a tool id over the limit")
	if err := w.update(tool(strings.Repeat("i", maxCallID), "read", "pending"), 1); err != nil {
		t.Fatal(err)
	}

	w = newWatch(true)
	for i := range maxOpen {
		if _, asked, err := w.ask(tool("c"+strconv.Itoa(i), "read", ""), "s"+strconv.Itoa(i)); err != nil || !asked {
			t.Fatalf("question %d: %v", i, err)
		}
	}
	_, _, err = w.ask(tool("last", "read", ""), "last")
	wantBypass(t, err, "the question after the limit")
}

func TestAWatchThatIsOffTracksNoCallsButReservesAndBoundsQuestions(t *testing.T) {
	w := newWatch(false)
	if err := w.update(tool("a", "execute", "completed"), 1); err != nil {
		t.Fatal(err)
	}
	seq, asked, err := w.ask(tool("a", "", ""), "s1")
	if err != nil || !asked || !w.holds("s1") || len(w.calls) != 0 {
		t.Fatalf("a watch that is off: asked %v, %v, holds %v, %d calls", asked, err, w.holds("s1"), len(w.calls))
	}
	w.answered(seq, true, 1)
	if w.holds("s1") {
		t.Fatal("an answered question still holds its id")
	}
	for i := range maxOpen {
		if _, asked, err := w.ask(tool("c", "", ""), "s"+strconv.Itoa(i)); err != nil || !asked {
			t.Fatalf("question %d: %v", i, err)
		}
	}
	if _, _, err := w.ask(tool("c", "", ""), "last"); !errors.Is(err, errTooManyQuestions) || errors.Is(err, ErrApprovalBypass) {
		t.Fatalf("the question after the limit: %v", err)
	}
}

func TestACancelledQuestionForACallWithNoKindDeniesItEvenAfterALaterApproval(t *testing.T) {
	w := newWatch(true)
	if _, asked, err := w.ask(tool("a", "", ""), "s1"); err != nil || asked {
		t.Fatalf("a question with no kind: asked %v, %v", asked, err)
	}
	approved(t, w, "a", "execute", "s2", 1)
	wantBypass(t, w.update(tool("a", "", "completed"), 5), "a completion after a cancelled question and a later approval")
}
