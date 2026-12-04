package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAFramesShapeIsCheckedFromItsHeader(t *testing.T) {
	for name, tc := range map[string]struct {
		kind   byte
		id     uint32
		length int
		ok     bool
	}{
		"open":                      {frameOpen, 1, 0, true},
		"open with a payload":       {frameOpen, 1, 1, false},
		"open with no number":       {frameOpen, 0, 0, false},
		"close":                     {frameClose, 9, 0, true},
		"close with a payload":      {frameClose, 9, 1, false},
		"close with no number":      {frameClose, 0, 0, false},
		"data":                      {frameData, 1, 1, true},
		"data of the largest size":  {frameData, 1, linkPayloadLimit, true},
		"data with nothing":         {frameData, 1, 0, false},
		"data over the limit":       {frameData, 1, linkPayloadLimit + 1, false},
		"data with a negative size": {frameData, 1, -1, false},
		"data with no number":       {frameData, 0, 1, false},
		"kind zero":                 {0, 1, 0, false},
		"request":                   {frameRequest, 1, 1, true},
		"request of the largest":    {frameRequest, 1, linkPayloadLimit, true},
		"request with nothing":      {frameRequest, 1, 0, false},
		"request over the limit":    {frameRequest, 1, linkPayloadLimit + 1, false},
		"request with no number":    {frameRequest, 0, 1, false},
		"reply":                     {frameReply, 1, 1, true},
		"reply of the largest":      {frameReply, 1, linkPayloadLimit, true},
		"reply with nothing":        {frameReply, 1, 0, false},
		"reply over the limit":      {frameReply, 1, linkPayloadLimit + 1, false},
		"reply with no number":      {frameReply, 0, 1, false},
		"an unknown kind":           {99, 1, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			if err := checkFrameShape(tc.kind, tc.id, tc.length); (err == nil) != tc.ok {
				t.Fatalf("got %v", err)
			}
		})
	}
}

func rawHeader(kind byte, id uint32, length uint32) []byte {
	head := make([]byte, frameHeaderLen)
	head[0] = kind
	binary.BigEndian.PutUint32(head[1:5], id)
	binary.BigEndian.PutUint32(head[5:9], length)
	return head
}

func TestTheReaderRefusesAHeaderBeforeItWaitsForOrAllocatesItsPayload(t *testing.T) {
	for name, head := range map[string][]byte{
		"a huge data frame":     rawHeader(frameData, 1, 1<<30),
		"a huge open frame":     rawHeader(frameOpen, 1, 1<<30),
		"the largest size":      rawHeader(frameData, 1, ^uint32(0)),
		"one byte over":         rawHeader(frameData, 1, linkPayloadLimit+1),
		"an unknown kind":       rawHeader(7, 1, 0),
		"a frame of no number":  rawHeader(frameClose, 0, 0),
		"an empty data frame":   rawHeader(frameData, 1, 0),
		"an open with a length": rawHeader(frameOpen, 1, 4),
	} {
		t.Run(name, func(t *testing.T) {
			a, b := net.Pipe()
			defer func() { _ = a.Close(); _ = b.Close() }()
			go func() { _, _ = a.Write(head) }()
			done := make(chan error, 1)
			go func() { _, err := linkReader{conn: b, within: 5 * time.Second}.next(); done <- err }()
			select {
			case err := <-done:
				if !errors.Is(err, errLinkFrame) {
					t.Fatalf("got %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the reader waited for a payload the header already ruled out")
			}
		})
	}
}

func TestEveryFramesPayloadIsItsOwnSliceAndNothingIsReusedBetweenFrames(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	w := &linkWriter{conn: a, limit: 5 * time.Second}
	go func() {
		_ = w.write(frameData, 1, []byte("first"))
		_ = w.write(frameData, 1, []byte("other"))
	}()
	r := linkReader{conn: b, within: 5 * time.Second}
	one, err := r.next()
	if err != nil {
		t.Fatal(err)
	}
	two, err := r.next()
	if err != nil {
		t.Fatal(err)
	}
	if string(one.payload) != "first" || string(two.payload) != "other" {
		t.Fatalf("%q then %q: the second frame wrote into the first one's bytes", one.payload, two.payload)
	}
}

func TestAFrameStartsWithItsFirstByteAndMustFinishWithinTheLimitOfThatByte(t *testing.T) {
	const within = 150 * time.Millisecond
	frame := func() []byte { return append(rawHeader(frameData, 1, 8), []byte("12345678")...) }
	next := func(t *testing.T, feed func(a net.Conn)) (linkFrame, time.Duration, error) {
		t.Helper()
		a, b := net.Pipe()
		t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
		go feed(a)
		start := time.Now()
		f, err := linkReader{conn: b, within: within}.next()
		return f, time.Since(start), err
	}
	t.Run("a header that stops after some bytes", func(t *testing.T) {
		_, took, err := next(t, func(a net.Conn) { _, _ = a.Write(frame()[:4]) })
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || took > 3*time.Second {
			t.Fatalf("%v after %v", err, took)
		}
	})
	t.Run("a header that stops after its first byte", func(t *testing.T) {
		_, took, err := next(t, func(a net.Conn) { _, _ = a.Write(frame()[:1]) })
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || took > 3*time.Second {
			t.Fatalf("%v after %v", err, took)
		}
	})
	t.Run("a payload that stops", func(t *testing.T) {
		_, took, err := next(t, func(a net.Conn) { _, _ = a.Write(frame()[:frameHeaderLen+3]) })
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || took > 3*time.Second {
			t.Fatalf("%v after %v", err, took)
		}
	})
	t.Run("a trickle that never stops long enough to time out one read", func(t *testing.T) {
		_, took, err := next(t, func(a net.Conn) {
			for _, c := range frame() {
				time.Sleep(within / 4)
				if _, err := a.Write([]byte{c}); err != nil {
					return
				}
			}
		})
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() || took > 3*time.Second {
			t.Fatalf("a slow frame kept the link: %v after %v", err, took)
		}
	})
	t.Run("a whole frame is read", func(t *testing.T) {
		f, _, err := next(t, func(a net.Conn) { _, _ = a.Write(frame()) })
		if err != nil || string(f.payload) != "12345678" || f.id != 1 || f.kind != frameData {
			t.Fatalf("%+v %v", f, err)
		}
	})
	t.Run("nothing before the first byte ends the wait", func(t *testing.T) {
		a, b := net.Pipe()
		defer func() { _ = a.Close(); _ = b.Close() }()
		r := linkReader{conn: b, within: within}
		go func() { _, _ = a.Write(frame()) }()
		if _, err := r.next(); err != nil {
			t.Fatal(err)
		}
		got := make(chan error, 1)
		go func() { _, err := r.next(); got <- err }()
		time.Sleep(4 * within)
		select {
		case err := <-got:
			t.Fatalf("an idle link ended: %v", err)
		default:
		}
		_, _ = a.Write(frame())
		if err := <-got; err != nil {
			t.Fatalf("the frame after a long wait: %v", err)
		}
	})
}

func TestTwoWritersNeverShareADeadlineSoOneStalledWriteEndsAtItsOwnLimit(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	w := &linkWriter{conn: a, limit: 400 * time.Millisecond}
	first := make(chan error, 1)
	start := time.Now()
	go func() { first <- w.write(frameData, 1, []byte("x")) }()
	time.Sleep(200 * time.Millisecond)
	second := make(chan error, 1)
	go func() { second <- w.write(frameData, 1, []byte("y")) }()
	select {
	case err := <-first:
		if err == nil || time.Since(start) > 550*time.Millisecond {
			t.Fatalf("the first write ended with %v after %v: a later writer moved its deadline", err, time.Since(start))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a stalled write never ended")
	}
	if err := <-second; err == nil {
		t.Fatal("a write after the link failed went through")
	}
}

func TestAWriteThatStallsEndsTheLinkAndEveryLaterWriteFails(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = b.Close() }()
	w := &linkWriter{conn: a, limit: 80 * time.Millisecond}
	if err := w.write(frameData, 1, []byte("x")); err == nil {
		t.Fatal("a write nobody read succeeded")
	}
	if err := w.write(frameClose, 1, nil); err == nil {
		t.Fatal("a later write succeeded")
	}
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := b.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the link was left open: %v", err)
	}
}

func TestTheInboxDeliversInOrderAndEndsOnlyItsOwnTunnelWhenItOverflows(t *testing.T) {
	var got [][]byte
	var failed atomic.Int32
	failedCh := make(chan struct{}, 4)
	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	var release sync.Once
	open := func() { release.Do(func() { close(gate) }) }
	t.Cleanup(open)
	b := startInbox(100, func(p []byte) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-gate
		got = append(got, p)
		return nil
	}, func() { failed.Add(1); failedCh <- struct{}{} })
	b.push(bytes.Repeat([]byte("a"), 40))
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the first chunk was never taken for delivery")
	}
	b.push(bytes.Repeat([]byte("b"), 60))
	b.push(bytes.Repeat([]byte("c"), 60))
	open()
	select {
	case <-failedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("an inbox past its limit never failed")
	}
	<-b.done
	if failed.Load() != 1 {
		t.Fatalf("failed %d times", failed.Load())
	}
	b.push([]byte("late"))
	if len(got) != 1 || string(got[0]) != string(bytes.Repeat([]byte("a"), 40)) {
		t.Fatalf("delivered %d chunks of an overflowed inbox", len(got))
	}
}

func TestTheInboxKeepsOrderAndStopsWhenClosedOrWhenDeliveryFails(t *testing.T) {
	t.Run("order", func(t *testing.T) {
		out := make(chan string, 16)
		b := startInbox(1<<20, func(p []byte) error { out <- string(p); return nil }, func() { t.Error("failed") })
		for _, s := range []string{"1", "2", "3", "4"} {
			b.push([]byte(s))
		}
		for _, want := range []string{"1", "2", "3", "4"} {
			if got := <-out; got != want {
				t.Fatalf("got %q want %q", got, want)
			}
		}
		b.close()
		<-b.done
	})
	t.Run("a failed delivery fails once and drops the rest", func(t *testing.T) {
		var calls, fails atomic.Int32
		b := startInbox(1<<20, func([]byte) error { calls.Add(1); return errors.New("closed") }, func() { fails.Add(1) })
		b.push([]byte("1"))
		b.push([]byte("2"))
		<-b.done
		if calls.Load() != 1 || fails.Load() != 1 {
			t.Fatalf("%d deliveries, %d failures", calls.Load(), fails.Load())
		}
	})
	t.Run("closed", func(t *testing.T) {
		var calls atomic.Int32
		hold := make(chan struct{})
		b := startInbox(1<<20, func([]byte) error { <-hold; calls.Add(1); return nil }, func() { t.Error("failed") })
		b.push([]byte("1"))
		time.Sleep(20 * time.Millisecond)
		b.push([]byte("2"))
		b.close()
		close(hold)
		<-b.done
		b.push([]byte("3"))
		if calls.Load() > 1 {
			t.Fatalf("%d deliveries after close", calls.Load())
		}
	})
}

func TestTheWriterRefusesAPayloadOverTheLimitAndWritesNothing(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	w := &linkWriter{conn: a, limit: time.Second}
	if err := w.write(frameData, 1, make([]byte, linkPayloadLimit+1)); !errors.Is(err, errLinkFrame) {
		t.Fatalf("got %v", err)
	}
	_ = b.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, _ := b.Read(make([]byte, 1)); n != 0 {
		t.Fatal("a refused frame was partly written")
	}
	if err := w.write(frameData, 1, make([]byte, linkPayloadLimit)); err == nil {
		t.Fatal("expected the write to wait for a reader")
	}
}
