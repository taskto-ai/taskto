//go:build linux || darwin || windows

package main

import (
	"bytes"
	"errors"
	"fmt"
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
		if err := c.run([]string{"status", "--json"}, &out); err != nil || out.String() != `{"state":"`+string(state)+`","active":false,"running":[]}`+"\n" {
			t.Fatalf("%q %v", out.String(), err)
		}
		out.Reset()
		if err := c.run([]string{"status"}, &out); err != nil || !strings.HasPrefix(out.String(), string(state)+": ") {
			t.Fatalf("%q %v", out.String(), err)
		}
	}
	for active, says := range map[bool]string{true: "runs the node", false: "does not seem to run"} {
		status.State, status.Active = nodes.ServiceUser, active
		var text, data bytes.Buffer
		if err := errors.Join(c.run([]string{"status"}, &text), c.run([]string{"status", "--json"}, &data)); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(text.String(), says) || !strings.Contains(data.String(), fmt.Sprintf(`"active":%t`, active)) {
			t.Fatalf("active %t: %q %q", active, text.String(), data.String())
		}
	}
	c.status = func() (nodes.ServiceStatus, error) { return status, errors.New("unreadable") }
	var out bytes.Buffer
	if c.run([]string{"status", "--json"}, &out) == nil || out.Len() != 0 {
		t.Fatalf("an unreadable state was printed: %q", out.String())
	}
}

func TestTheRunningWorkIsPrintedOnlyWhenItWasRead(t *testing.T) {
	running := []nodeactivity.Item{{Kind: nodeactivity.Job}}
	live := func() ([]nodeactivity.Item, error) { return running, nil }
	var out bytes.Buffer
	if err := runNodeRunning([]string{"--json"}, &out, live); err != nil || out.String() != `{"running":[{"kind":"job"}]}`+"\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
	for _, args := range [][]string{nil, {"status"}, {"--json", "x"}} {
		if runNodeRunning(args, io.Discard, live) == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	out.Reset()
	if runNodeRunning([]string{"--json"}, &out, func() ([]nodeactivity.Item, error) { return nil, errors.New("unreadable") }) == nil || out.Len() != 0 {
		t.Fatalf("unreadable work was printed: %q", out.String())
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
