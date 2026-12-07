package nodes

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func handBuiltPost(token, approval, message string) []byte {
	body := append([]byte{byte(len(token) >> 8 & math.MaxUint8), byte(len(token) & math.MaxUint8)}, token...)
	body = append(body, byte(len(approval)&math.MaxUint8))
	body = append(body, approval...)
	return append(body, message...)
}

func handBuiltPoll(token, approval string) []byte {
	return append(append([]byte{byte(len(token) >> 8 & math.MaxUint8), byte(len(token) & math.MaxUint8)}, token...), approval...)
}

type relayAnswer struct {
	reply RelayReply
	err   error
}

func (r *nodeRig) relayPost(approval string, message string) chan relayAnswer {
	link := r.nodeLink()
	out := make(chan relayAnswer, 1)
	go func() {
		reply, err := link.PostMCP(context.Background(), goodTurn, approval, []byte(message))
		out <- relayAnswer{reply, err}
	}()
	return out
}

func wantRelay(t *testing.T, out chan relayAnswer) relayAnswer {
	t.Helper()
	select {
	case a := <-out:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not finish")
		return relayAnswer{}
	}
}

func TestTheNodesCallsSendExactlyTheBytesTheGateParsesAndReturnTheServersAnswer(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	out := r.relayPost(goodApproval, goodMessage)
	r.wantRequest(1, relayOpMCP, string(handBuiltPost(goodTurn, goodApproval, goodMessage)))
	r.harness.send(frameReply, 1, append([]byte{statusOK}, encodeRelayReply(409, []byte("refused"))...))
	if a := wantRelay(t, out); a.err != nil || a.reply.Status != 409 || string(a.reply.Body) != "refused" {
		t.Fatalf("got %+v", a)
	}
	link := r.nodeLink()
	poll := make(chan relayAnswer, 1)
	go func() {
		reply, err := link.PollApproval(context.Background(), goodTurn, goodApproval)
		poll <- relayAnswer{reply, err}
	}()
	r.wantRequest(2, relayOpApproval, string(handBuiltPoll(goodTurn, goodApproval)))
	r.harness.send(frameReply, 2, append([]byte{statusOK}, encodeRelayReply(200, []byte(`{"state":"allowed"}`))...))
	if a := wantRelay(t, poll); a.err != nil || a.reply.Status != 200 || string(a.reply.Body) != `{"state":"allowed"}` {
		t.Fatalf("got %+v", a)
	}
}

func TestEveryStatusTheGateMayRelayReachesTheCallerAndAnyOtherIsAReplyError(t *testing.T) {
	for name, c := range map[string]struct {
		payload []byte
		status  int
		err     error
	}{
		"200":               {encodeRelayReply(200, []byte("a")), 200, nil},
		"202 with no body":  {encodeRelayReply(202, nil), 202, nil},
		"299":               {encodeRelayReply(299, nil), 299, nil},
		"404":               {encodeRelayReply(404, []byte("no")), 404, nil},
		"409":               {encodeRelayReply(409, []byte("ask")), 409, nil},
		"599":               {encodeRelayReply(599, nil), 599, nil},
		"empty":             {nil, 0, ErrRelayReply},
		"one byte":          {[]byte{1}, 0, ErrRelayReply},
		"zero":              {[]byte{0, 0}, 0, ErrRelayReply},
		"199":               {[]byte{0, 199}, 0, ErrRelayReply},
		"300":               {[]byte{1, 44}, 0, ErrRelayReply},
		"307 and a body":    {append([]byte{1, 51}, "x"...), 0, ErrRelayReply},
		"399":               {[]byte{1, 143}, 0, ErrRelayReply},
		"600":               {[]byte{2, 88}, 0, ErrRelayReply},
		"the largest value": {[]byte{255, 255}, 0, ErrRelayReply},
	} {
		t.Run(name, func(t *testing.T) {
			r := startNodeRig(t, idleHandler(), linkLimits{})
			out := r.relayPost("", goodMessage)
			r.wantRequest(1, relayOpMCP, string(handBuiltPost(goodTurn, "", goodMessage)))
			r.harness.send(frameReply, 1, append([]byte{statusOK}, c.payload...))
			a := wantRelay(t, out)
			if !errors.Is(a.err, c.err) || a.reply.Status != c.status {
				t.Fatalf("got %+v", a)
			}
		})
	}
}

func TestTheGatesRefusalsReachTheCallerAsTheirOwnErrors(t *testing.T) {
	for status, want := range map[byte]error{statusUnsupported: ErrRequestUnsupported, statusFailed: ErrRequestFailed, statusBusy: ErrRequestBusy} {
		r := startNodeRig(t, idleHandler(), linkLimits{})
		out := r.relayPost("", goodMessage)
		r.wantRequest(1, relayOpMCP, string(handBuiltPost(goodTurn, "", goodMessage)))
		r.answer(1, status, "")
		if a := wantRelay(t, out); !errors.Is(a.err, want) || a.reply.Body != nil {
			t.Fatalf("status %d: %+v", status, a)
		}
	}
}

func TestARelayCallWithABadArgumentWritesNoFrameAndTakesNoNumber(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	bad := []func() error{
		func() error { _, err := link.PostMCP(t.Context(), "", "", []byte(goodMessage)); return err },
		func() error { _, err := link.PostMCP(t.Context(), "a b", "", []byte(goodMessage)); return err },
		func() error { _, err := link.PostMCP(t.Context(), goodTurn, "na_1", []byte(goodMessage)); return err },
		func() error { _, err := link.PostMCP(t.Context(), goodTurn, "", []byte("[]")); return err },
		func() error { _, err := link.PostMCP(t.Context(), goodTurn, "", nil); return err },
		func() error { _, err := link.PollApproval(t.Context(), goodTurn, ""); return err },
		func() error {
			_, err := link.PollApproval(t.Context(), strings.Repeat("a", relayTokenMax+1), goodApproval)
			return err
		},
	}
	for i, call := range bad {
		if err := call(); !errors.Is(err, ErrRelayArgument) {
			t.Fatalf("call %d: got %v", i, err)
		}
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
	out := r.relayPost("", goodMessage)
	r.wantRequest(1, relayOpMCP, string(handBuiltPost(goodTurn, "", goodMessage)))
	r.answer(1, statusFailed, "")
	wantRelay(t, out)
}

func TestAMessageThatDoesNotFitTheFrameFailsBeforeAnyFrame(t *testing.T) {
	r := startNodeRig(t, idleHandler(), linkLimits{})
	link := r.nodeLink()
	message := `{"a":"` + strings.Repeat("x", requestBodyLimit) + `"}`
	if _, err := link.PostMCP(t.Context(), goodTurn, "", []byte(message)); !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("got %v", err)
	}
	select {
	case f := <-r.harness.frames:
		t.Fatalf("a frame was written: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTheEncodersAndTheGatesParsersAgreeOnEveryFixture(t *testing.T) {
	maxToken := strings.Repeat("a", relayTokenMax)
	posts := []struct {
		name, token, approval, message string
		ok                             bool
	}{
		{"plain", goodTurn, "", goodMessage, true},
		{"with an approval", goodTurn, goodApproval, goodMessage, true},
		{"a one byte token", "a", "", "{}", true},
		{"the longest token", maxToken, "", "{}", true},
		{"a token one over", maxToken + "a", "", "{}", false},
		{"no token", "", "", "{}", false},
		{"a dot dash underscore token", "a.b-c_d", "", "{}", true},
		{"a token with a colon", "a:b", "", "{}", false},
		{"a token with a control byte", "a\x01b", "", "{}", false},
		{"an approval of 34", goodTurn, goodApproval[:34], "{}", false},
		{"an approval of 36", goodTurn, goodApproval + "0", "{}", false},
		{"an approval with a capital", goodTurn, "na_" + strings.Repeat("0A", 16), "{}", false},
		{"white space around", goodTurn, "", " \r\n\t{}\n ", true},
		{"a vertical tab around", goodTurn, "", "\v{}", false},
		{"a nested object", goodTurn, "", `{"a":{"b":[1,2,{"c":null}]}}`, true},
		{"a second value", goodTurn, "", "{}{}", false},
		{"an array", goodTurn, "", "[{}]", false},
		{"a number", goodTurn, "", "1", false},
		{"invalid UTF-8", goodTurn, "", "{\"a\":\"\xc3\x28\"}", false},
		{"valid multi byte UTF-8", goodTurn, "", `{"a":"é✓"}`, true},
		{"a missing message", goodTurn, "", "", false},
	}
	for _, c := range posts {
		t.Run("post "+c.name, func(t *testing.T) {
			body, err := encodeMCPBody(c.token, c.approval, []byte(c.message))
			if (err == nil) != c.ok {
				t.Fatalf("the encoder said %v", err)
			}
			gateSide := handBuiltPost(c.token, c.approval, c.message)
			call, ok := decodeMCPBody(gateSide)
			if ok != c.ok {
				t.Fatalf("the gate said %v", ok)
			}
			if c.ok && (string(body) != string(gateSide) || call.token != c.token || call.approval != c.approval || string(call.message) != c.message) {
				t.Fatalf("got %+v from %q", call, body)
			}
		})
	}
	polls := []struct {
		name, token, approval string
		ok                    bool
	}{
		{"plain", goodTurn, goodApproval, true},
		{"the longest token", maxToken, goodApproval, true},
		{"a token one over", maxToken + "a", goodApproval, false},
		{"no approval", goodTurn, "", false},
		{"an approval of 34", goodTurn, goodApproval[:34], false},
		{"an approval of 36", goodTurn, goodApproval + "0", false},
		{"a path in the approval", goodTurn, "na_" + strings.Repeat("0", 29) + "/..", false},
		{"a bad token", "a b", goodApproval, false},
	}
	for _, c := range polls {
		t.Run("poll "+c.name, func(t *testing.T) {
			body, err := encodePollBody(c.token, c.approval)
			if (err == nil) != c.ok {
				t.Fatalf("the encoder said %v", err)
			}
			gateSide := handBuiltPoll(c.token, c.approval)
			call, ok := decodePollBody(gateSide)
			if ok != c.ok {
				t.Fatalf("the gate said %v", ok)
			}
			if c.ok && (string(body) != string(gateSide) || call.token != c.token || call.approval != c.approval) {
				t.Fatalf("got %+v from %q", call, body)
			}
		})
	}
}

func TestTheOneStatusPredicateHasItsEdges(t *testing.T) {
	for status, want := range map[int]bool{0: false, 100: false, 101: false, 199: false, 200: true, 299: true, 300: false, 399: false, 400: true, 599: true, 600: false, 65535: false} {
		if validRelayStatus(status) != want {
			t.Fatalf("status %d", status)
		}
	}
}
