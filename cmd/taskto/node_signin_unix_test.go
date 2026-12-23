//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodes"
)

type signInRun struct {
	state  string
	cli    cliworker.CLI
	number int
}

func recordSignIns(t *testing.T, result error) *[]signInRun {
	t.Helper()
	var runs []signInRun
	was := signInOnNode
	t.Cleanup(func() { signInOnNode = was })
	signInOnNode = func(c nodes.NodeCLIConfig, cli cliworker.CLI, number int, _ nodes.SignInTerminal) error {
		runs = append(runs, signInRun{c.State, cli, number})
		return result
	}
	return &runs
}

func TestNodeLoginRunsTheNamedAccountsSignIn(t *testing.T) {
	open, home := openFolderState(t)
	runs := recordSignIns(t, nil)
	var out bytes.Buffer
	for _, args := range [][]string{{"claude"}, {"codex", "--account", "3"}} {
		if err := runNodeSignIn(args, &out, open); err != nil {
			t.Fatal(err)
		}
	}
	want := []signInRun{{home + "/state", cliworker.Claude, 1}, {home + "/state", cliworker.Codex, 3}}
	if len(*runs) != 2 || (*runs)[0] != want[0] || (*runs)[1] != want[1] {
		t.Fatalf("%+v", *runs)
	}
	if !strings.Contains(out.String(), "press Check again") {
		t.Fatalf("%q", out.String())
	}
}

func TestNodeLoginRefusesWhatItDoesNotKnowBeforeItOpensTheState(t *testing.T) {
	runs := recordSignIns(t, nil)
	open := func() (*nodes.NodeState, error) {
		t.Error("the state was opened")
		return nil, errors.New("no")
	}
	for _, args := range [][]string{nil, {"bash"}, {"antigravity"}, {"claude", "extra"}, {"claude", "--account", "0"}, {"claude", "--account", "10"}, {"claude", "--account", "x"}, {"claude", "--slot", "2"}, {"--account", "2"}} {
		if err := runNodeSignIn(args, &bytes.Buffer{}, open); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	if len(*runs) != 0 {
		t.Fatalf("%+v", *runs)
	}
}

func TestNodeLoginThatDidNotFinishSaysNothingOfAConnection(t *testing.T) {
	open, _ := openFolderState(t)
	recordSignIns(t, cliworker.ErrSignInUnfinished)
	var out bytes.Buffer
	if err := runNodeSignIn([]string{"grok"}, &out, open); !errors.Is(err, cliworker.ErrSignInUnfinished) || out.Len() != 0 {
		t.Fatalf("%q %v", out.String(), err)
	}
}

func TestNodeLoginIsANodeCommand(t *testing.T) {
	if err := runNodeGate([]string{"login"}); !errors.Is(err, errSignInUsage) {
		t.Fatalf("err = %v", err)
	}
}
