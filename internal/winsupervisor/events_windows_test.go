package winsupervisor

import (
	"regexp"
	"testing"

	"golang.org/x/sys/windows"
)

func TestEventsAreAClosedListOfFixedWords(t *testing.T) {
	word := regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)
	ids := map[uint32]bool{}
	texts := map[string]bool{}
	for _, e := range Events {
		if e.ID < 10 || ids[e.ID] || texts[e.Text] || !word.MatchString(e.Text) {
			t.Errorf("%+v", e)
		}
		ids[e.ID], texts[e.Text] = true, true
	}
	if len(Events) != 6 {
		t.Fatal(len(Events))
	}
}

func TestStatusReplyFollowsTheHealthAndDecodesStrictly(t *testing.T) {
	defer func() { health.gate.Store(false); health.node.Store(false) }()
	for _, c := range []struct{ gate, node bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		health.gate.Store(c.gate)
		health.node.Store(c.node)
		gate, node, ok := DecodeStatus(StatusReply())
		if !ok || gate != c.gate || node != c.node {
			t.Errorf("%+v: %v %v %v", c, gate, node, ok)
		}
	}
	for _, bad := range [][]byte{nil, {'S'}, {'S', '4'}, {'S', '/'}, {'X', '0'}, {'S', '0', '0'}} {
		if _, _, ok := DecodeStatus(bad); ok {
			t.Errorf("%q decoded", bad)
		}
	}
}

func TestLaunchesAndRefusalsAreReportedWithFixedEvents(t *testing.T) {
	var got []Event
	previous := emit
	emit = func(e Event) { got = append(got, e) }
	defer func() { emit = previous }()
	person, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	must(t, err)
	gate, err := windows.StringToSid("S-1-5-21-1-2-3-1002")
	must(t, err)
	err = runBoth(t.Context(), Session{}, person, gate, nil)
	if err == nil || len(got) != 1 || got[0] != EventGateRefused {
		t.Fatal(err, got)
	}
}
