package nodes

import (
	"bytes"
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
	// The exchange leaves the stream usable and does not consume later traffic.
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
		{"wrong version", append(bytes.Clone(nodeCompatibility[:len(nodeCompatibility)-1]), 2)},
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
			if err := <-result; err == nil {
				t.Fatal("accepted incompatible frame")
			}
			if _, err := gate.Write([]byte("x")); err == nil {
				t.Fatal("failed exchange left stream open")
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
	if _, err := node.Write([]byte("x")); err == nil {
		t.Fatal("timed-out stream remains open")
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
	if _, err := node.Write([]byte("x")); err == nil {
		t.Fatal("failed exchange left stream open")
	}
}
