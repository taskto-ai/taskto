package nodes

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func pairReply(t *testing.T, status pairStatus, phrase string) []byte {
	t.Helper()
	reply, err := encodePairReply(status, phrase)
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestPairThroughReportsEveryFixedStatus(t *testing.T) {
	req := testPairRequest()
	for _, c := range []struct {
		status pairStatus
		phrase string
		want   string
	}{
		{pairPaired, "amber moon river", "Paired. Confirm the computer in Settings when it shows this phrase: amber moon river"},
		{pairRefused, "", "the server refused the code"},
		{pairAlreadyPaired, "", "already paired"},
		{pairBusy, "", "another pairing is in progress"},
		{pairNotRunning, "", "the node is not running"},
		{pairFailed, "", "outcome is unknown"},
	} {
		var lines []string
		err := PairThrough(func([]byte) ([]byte, error) { return pairReply(t, c.status, c.phrase), nil }, req.Server, req.Code, req.Name, func(l string) { lines = append(lines, l) })
		got := strings.Join(lines, "\n")
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, c.want) || (c.status == pairPaired) != (err == nil) {
			t.Errorf("status %d: %q, %v", c.status, got, err)
		}
	}
}

func TestPairThroughSendsOneFrameWithTheRequest(t *testing.T) {
	req := testPairRequest()
	var sent []byte
	_ = PairThrough(func(b []byte) ([]byte, error) { sent = b; return pairReply(t, pairRefused, ""), nil }, req.Server, req.Code, req.Name, func(string) {})
	reader := bytes.NewReader(sent)
	body, err := readPairFrame(reader)
	if err != nil || reader.Len() != 0 {
		t.Fatal(err, reader.Len())
	}
	got, err := decodePairRequest(body)
	if err != nil || got != req {
		t.Fatal(got, err)
	}
}

func TestPairThroughRefusesWhatIsNotOneValidReply(t *testing.T) {
	req := testPairRequest()
	for name, send := range map[string]func([]byte) ([]byte, error){
		"garbage":   func([]byte) ([]byte, error) { return []byte{9, 9}, nil },
		"trailing":  func([]byte) ([]byte, error) { return append(pairReply(t, pairRefused, ""), 0), nil },
		"truncated": func([]byte) ([]byte, error) { return []byte{0}, nil },
		"failed":    func([]byte) ([]byte, error) { return nil, errors.New("lost") },
	} {
		err := PairThrough(send, req.Server, req.Code, req.Name, func(string) { t.Errorf("%s: printed a line", name) })
		if err == nil || !strings.Contains(err.Error(), "outcome is unknown") {
			t.Errorf("%s: %v", name, err)
		}
	}
	err := PairThrough(func([]byte) ([]byte, error) { return nil, ErrPairUnreachable }, req.Server, req.Code, req.Name, func(string) {})
	if err == nil || err.Error() != "the node supervisor did not answer" {
		t.Fatal(err)
	}
	if err := PairThrough(func([]byte) ([]byte, error) { t.Fatal("sent"); return nil, nil }, req.Server, "bad", req.Name, func(string) {}); err == nil {
		t.Fatal("a bad code was sent")
	}
}
