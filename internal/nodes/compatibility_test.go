package nodes

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestCompatibilityExchange(t *testing.T) {
	node, gate := net.Pipe()
	defer node.Close()
	defer gate.Close()
	result := make(chan error, 1)
	go func() { result <- exchangeCompatibility(gate, false, time.Now().Add(time.Second)) }()
	if err := exchangeCompatibility(node, true, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = gate.Write([]byte("next")) }()
	var next [4]byte
	if _, err := io.ReadFull(node, next[:]); err != nil || string(next[:]) != "next" {
		t.Fatalf("subsequent traffic: %q, %v", next, err)
	}
}

func TestCompatibilityRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame []byte
	}{
		{"wrong role", gateCompatibility},
		{"wrong version", append(bytes.Clone(nodeCompatibility[:len(nodeCompatibility)-1]), 5)},
		{"the wire without the stop frame", append(bytes.Clone(nodeCompatibility[:len(nodeCompatibility)-1]), 3)},
		{"the framing-only wire's version", append(bytes.Clone(nodeCompatibility[:len(nodeCompatibility)-1]), 2)},
		{"the unframed wire's version", append(bytes.Clone(nodeCompatibility[:len(nodeCompatibility)-1]), 1)},
		{"truncated", nodeCompatibility[:3]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer, gate := net.Pipe()
			defer peer.Close()
			result := make(chan error, 1)
			go func() { result <- exchangeCompatibility(gate, false, time.Now().Add(time.Second)) }()
			if _, err := peer.Write(tc.frame); err != nil {
				t.Fatal(err)
			}
			if tc.name == "truncated" {
				_ = peer.Close()
			}
			var timeout net.Error
			if err := <-result; err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
				t.Fatalf("expected frame rejection before the deadline: %v", err)
			}
			if _, err := gate.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("expected a closed stream: %v", err)
			}
		})
	}
}

func TestCompatibilityDeadline(t *testing.T) {
	node, peer := net.Pipe()
	defer peer.Close()
	if err := exchangeCompatibility(node, true, time.Now().Add(20*time.Millisecond)); err == nil {
		t.Fatal("accepted silent peer")
	}
	if _, err := node.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected a closed stream after timeout: %v", err)
	}
}

func TestCompatibilityNodeRejectsReply(t *testing.T) {
	node, peer := net.Pipe()
	defer peer.Close()
	result := make(chan error, 1)
	go func() { result <- exchangeCompatibility(node, true, time.Now().Add(time.Second)) }()
	request := make([]byte, len(nodeCompatibility))
	if _, err := io.ReadFull(peer, request); err != nil || !bytes.Equal(request, nodeCompatibility) {
		t.Fatalf("request: %q, %v", request, err)
	}
	if _, err := peer.Write(nodeCompatibility); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil {
		t.Fatal("accepted reflected node frame")
	}
	if _, err := node.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected a closed stream: %v", err)
	}
}

func TestTheNodeRefusesAGateFrameOfAnotherVersion(t *testing.T) {
	for name, frame := range map[string][]byte{
		"the unframed wire's version":     append(bytes.Clone(gateCompatibility[:len(gateCompatibility)-1]), 1),
		"a later version":                 append(bytes.Clone(gateCompatibility[:len(gateCompatibility)-1]), 5),
		"the wire without the stop frame": append(bytes.Clone(gateCompatibility[:len(gateCompatibility)-1]), 3),
		"the framing-only wire's version": append(bytes.Clone(gateCompatibility[:len(gateCompatibility)-1]), 2),
	} {
		t.Run(name, func(t *testing.T) {
			peer, node := net.Pipe()
			defer peer.Close()
			result := make(chan error, 1)
			go func() { result <- exchangeCompatibility(node, true, time.Now().Add(time.Second)) }()
			buf := make([]byte, len(nodeCompatibility))
			if _, err := io.ReadFull(peer, buf); err != nil {
				t.Fatal(err)
			}
			if _, err := peer.Write(frame); err != nil {
				t.Fatal(err)
			}
			var timeout net.Error
			if err := <-result; err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
				t.Fatalf("expected frame rejection before the deadline: %v", err)
			}
		})
	}
}

func TestTheMarkersAreVersionFourOnBothSides(t *testing.T) {
	nodeMarker, gateMarker := []byte("taskto-node\x00\x00\x00\x04"), []byte("taskto-gate\x00\x00\x00\x04")
	if !bytes.Equal(nodeCompatibility, nodeMarker) || !bytes.Equal(gateCompatibility, gateMarker) {
		t.Fatalf("%q %q", nodeCompatibility, gateCompatibility)
	}
	t.Run("the node sends its marker and accepts the gate's", func(t *testing.T) {
		near, far := net.Pipe()
		defer far.Close()
		result := make(chan error, 1)
		go func() { result <- exchangeCompatibility(near, true, time.Now().Add(2*time.Second)) }()
		got := make([]byte, len(nodeMarker))
		if _, err := io.ReadFull(far, got); err != nil || !bytes.Equal(got, nodeMarker) {
			t.Fatalf("the node sent %q %v", got, err)
		}
		if _, err := far.Write(gateMarker); err != nil {
			t.Fatal(err)
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the gate accepts the node's marker and sends its own", func(t *testing.T) {
		near, far := net.Pipe()
		defer far.Close()
		result := make(chan error, 1)
		go func() { result <- exchangeCompatibility(near, false, time.Now().Add(2*time.Second)) }()
		if _, err := far.Write(nodeMarker); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(gateMarker))
		if _, err := io.ReadFull(far, got); err != nil || !bytes.Equal(got, gateMarker) {
			t.Fatalf("the gate sent %q %v", got, err)
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	})
}
