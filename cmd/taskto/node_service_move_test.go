//go:build linux || darwin || windows

package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodes"
)

func TestTheServiceStatusIsOneWordAProgramCanRead(t *testing.T) {
	status := nodes.ServiceStatus{Running: []nodeactivity.Item{}}
	c := nodeServiceCommands{status: func() (nodes.ServiceStatus, error) { return status, nil }}
	for _, state := range []nodes.ServiceState{nodes.ServiceNone, nodes.ServiceUser, nodes.ServiceProtected} {
		status.State = state
		var out bytes.Buffer
		if err := c.run([]string{"status", "--json"}, &out); err != nil || out.String() != `{"state":"`+string(state)+`","running":[]}`+"\n" {
			t.Fatalf("%q %v", out.String(), err)
		}
		out.Reset()
		if err := c.run([]string{"status"}, &out); err != nil || !strings.HasPrefix(out.String(), string(state)+": ") {
			t.Fatalf("%q %v", out.String(), err)
		}
	}
	c.status = func() (nodes.ServiceStatus, error) { return status, errors.New("unreadable") }
	var out bytes.Buffer
	if c.run([]string{"status", "--json"}, &out) == nil || out.Len() != 0 {
		t.Fatalf("an unreadable state was printed: %q", out.String())
	}
}

func TestOnlyTheRemoveWordRemovesTheService(t *testing.T) {
	removed := 0
	c := nodeServiceCommands{
		status: func() (nodes.ServiceStatus, error) { return nodes.ServiceStatus{State: nodes.ServiceNone}, nil },
		remove: func(io.Writer) error { removed++; return nil },
	}
	for _, args := range [][]string{nil, {"stop"}, {"remove", "--force"}, {"remove", "now"}, {"status", "remove"}, {"status", "--json", "x"}} {
		if c.run(args, io.Discard) == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	if removed != 0 {
		t.Fatal("something else removed the service")
	}
	if err := c.run([]string{"remove"}, io.Discard); err != nil || removed != 1 {
		t.Fatalf("%d %v", removed, err)
	}
}
