//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func TestTheTerminalCommandTurnsTheSwitchOnAndOff(t *testing.T) {
	open := openTempState(t)
	run := func(word string) string {
		t.Helper()
		var out bytes.Buffer
		if err := runNodeTerminal([]string{word}, &out, open); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := run("status"); got != "off\n" {
		t.Fatalf("a new computer is %q", got)
	}
	if got := run("on"); !strings.Contains(got, "everything your account can") || !strings.Contains(got, "passes through the taskto server") {
		t.Fatalf("what on allows is not said: %q", got)
	}
	if got := run("status"); got != "on\n" {
		t.Fatalf("after on it is %q", got)
	}
	run("off")
	if got := run("status"); got != "off\n" {
		t.Fatalf("after off it is %q", got)
	}
}

func TestTheTerminalCommandTakesOneKnownWord(t *testing.T) {
	opened := false
	open := func() (*nodes.NodeState, error) { opened = true; return nil, errors.New("not to be opened") }
	for _, args := range [][]string{nil, {""}, {"ON"}, {"on", "off"}, {"on", "--force"}, {"toggle"}} {
		if err := runNodeTerminal(args, &bytes.Buffer{}, open); err == nil || opened {
			t.Errorf("%q: %v, state opened %v", args, err, opened)
		}
	}
}

func TestADamagedSettingsFileIsNeverSwitched(t *testing.T) {
	open := openTempState(t)
	state, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	damaged := []byte(`{"terminal":{"on":"yes"}}`)
	if err := state.Root.WriteFile("node.json", damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"on", "off", "status"} {
		var out bytes.Buffer
		if err := runNodeTerminal([]string{word}, &out, open); err == nil || out.Len() != 0 {
			t.Errorf("%s: %v %q", word, err, out.String())
		}
	}
	if left, err := state.Root.ReadFile("node.json"); err != nil || !bytes.Equal(left, damaged) {
		t.Fatalf("%s %v", left, err)
	}
}

func TestTheNodeProgramServesTerminalsAndSweepsBeforeItsTurns(t *testing.T) {
	state, err := openTempState(t)()
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if err := state.Root.Mkdir("terminals", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := state.Root.WriteFile("terminals/old.new", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("the turns' sweep")
	opts := withNodeTerminals(nodes.NodeOptions{Sweep: func() error { return failed }}, state)
	if opts.Terminals == nil {
		t.Fatal("the node has no terminals")
	}
	if err := opts.Sweep(); !errors.Is(err, failed) {
		t.Fatalf("the turns were not swept: %v", err)
	}
	if _, err := state.Root.Lstat("terminals/old.new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the terminals were not swept: %v", err)
	}
	if err := withNodeTerminals(nodes.NodeOptions{}, state).Sweep(); err != nil {
		t.Fatal(err)
	}
}
