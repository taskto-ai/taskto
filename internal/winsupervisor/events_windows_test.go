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

func TestAnswerServesOnlyTheTwoOneByteQueries(t *testing.T) {
	defer health.localData.Store(nil)
	if _, ok := Answer([]byte{'S', 'S'}); ok {
		t.Fatal("a longer message was answered")
	}
	if _, ok := Answer([]byte{'X'}); ok {
		t.Fatal("an unknown query was answered")
	}
	if _, ok := Answer([]byte{StatusRequest}); !ok {
		t.Fatal("status")
	}
	reply, ok := Answer([]byte{LocalRequest})
	if path, decoded := DecodeLocal(reply); !ok || decoded || path != "" {
		t.Fatalf("no session must give no path: %q %v %v", reply, ok, decoded)
	}
	redirected := `D:\Redirected\Local`
	health.localData.Store(&redirected)
	reply, _ = Answer([]byte{LocalRequest})
	if path, ok := DecodeLocal(reply); !ok || path != redirected {
		t.Fatalf("%q %v", path, ok)
	}
	long := string(make([]byte, localReplyMax))
	health.localData.Store(&long)
	reply, _ = Answer([]byte{LocalRequest})
	if _, ok := DecodeLocal(reply); ok {
		t.Fatal("a path over the limit was sent")
	}
}

func TestNodeReplyCarriesTheNodesProcessIDOnlyWhileItRuns(t *testing.T) {
	defer func() { health.node.Store(false); health.nodePID.Store(0) }()
	health.node.Store(false)
	health.nodePID.Store(4242)
	if pid, ok := DecodeNode(nodeReply()); !ok || pid != 0 {
		t.Fatal("a stopped node has a process id", pid, ok)
	}
	health.node.Store(true)
	if pid, ok := DecodeNode(nodeReply()); !ok || pid != 4242 {
		t.Fatal(pid, ok)
	}
	if reply, ok := Answer([]byte{NodeRequest}); !ok || string(reply) != "N4242" {
		t.Fatalf("%q %v", reply, ok)
	}
	for _, bad := range [][]byte{nil, {'S'}, {'N', '0'}, {'N', '-', '1'}, {'N', '0', '7'}, []byte("N4294967296"), []byte("N1x"), []byte("N 1")} {
		if _, ok := DecodeNode(bad); ok {
			t.Errorf("%q decoded", bad)
		}
	}
}
