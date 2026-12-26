package nodeactivity

import "testing"

func TestAHoldIsAskedAndAnsweredByNumber(t *testing.T) {
	if number, found := ParseHoldOrder(HoldOrder(12)); !found || number != 12 {
		t.Errorf("%d %v", number, found)
	}
	for _, reply := range []HoldReply{{1, true}, {999, false}} {
		line := string(reply.Line())
		if back, found := ParseHoldReply(line[:len(line)-1]); !found || back != reply {
			t.Errorf("%q: %+v %v", line, back, found)
		}
	}
	for _, line := range []string{"", "hold", "hold 0", "hold 01", "hold 1 ", "hold -1", "resume", "hold 1234567890"} {
		if _, found := ParseHoldOrder(line); found {
			t.Errorf("%q is an order", line)
		}
	}
	for _, line := range []string{"", "taskto-held 1", "taskto-held 1 maybe", "taskto-held 0 yes", " taskto-held 1 yes", "taskto-held 1 yes\n"} {
		if _, found := ParseHoldReply(line); found {
			t.Errorf("%q is an answer", line)
		}
	}
}
