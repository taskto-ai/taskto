//go:build linux || darwin || windows

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

func TestTheCLIsAreListedForAPersonAndForAProgram(t *testing.T) {
	found := nodereport.SignIns{CLIs: []nodereport.SignIn{{CLI: "claude", Installed: true, State: nodereport.SignedIn}, {CLI: "grok", State: nodereport.Unknown}}}
	open := func() (*nodes.NodeState, error) { return &nodes.NodeState{}, nil }
	look := func(context.Context, *nodes.NodeState) (nodereport.SignIns, error) { return found, nil }
	for want, args := range map[string][]string{
		"claude\tinstalled\tsigned_in\ngrok\tnot installed\tunknown\n":                                                               nil,
		`{"clis":[{"cli":"claude","installed":true,"state":"signed_in"},{"cli":"grok","installed":false,"state":"unknown"}]}` + "\n": {"--json"},
	} {
		var out bytes.Buffer
		if err := runNodeCLIs(args, &out, open, look); err != nil || out.String() != want {
			t.Errorf("%q: %q %v", args, out.String(), err)
		}
	}
	opened := false
	never := func() (*nodes.NodeState, error) { opened = true; return nil, errors.New("opened") }
	for _, args := range [][]string{{""}, {"claude"}, {"--json", "x"}, {"--json=true"}} {
		if err := runNodeCLIs(args, &bytes.Buffer{}, never, look); err == nil || opened {
			t.Errorf("%q: %v, state opened %v", args, err, opened)
		}
	}
}

func TestPairingAnswersAPersonInWordsAndAProgramInJSON(t *testing.T) {
	const server, code = "https://a.example", "SECRETCODE"
	run := func(stdin string, args ...string) (string, int, error) {
		var out bytes.Buffer
		calls := 0
		err := runNodePair(append([]string{"--server", server, "--name", "desk"}, args...), strings.NewReader(stdin), &out, nil, func(_, got, _ string, paired func(string)) error {
			calls++
			if got != code {
				t.Errorf("the code arrived as %q", got)
			}
			paired("one two three")
			return nil
		}, nextAfterPairing)
		return out.String(), calls, err
	}
	const said = "Paired. Confirm the computer in Settings when it shows this phrase: one two three\nThen run: taskto node serve\n"
	if out, _, err := run("", "--code", code); err != nil || out != said {
		t.Fatalf("%q %v", out, err)
	}
	if out, _, err := run(code + "\n"); err != nil || out != "Pairing code: "+said {
		t.Fatalf("%q %v", out, err)
	}
	if out, _, err := run(code+"\n", "--json"); err != nil || out != `{"phrase":"one two three"}`+"\n" {
		t.Fatalf("%q %v", out, err)
	}
	if out, calls, err := run(code+"\n", "--json", "--code", code); err == nil || calls != 0 || out != "" || strings.Contains(err.Error(), code) {
		t.Fatalf("a code in the arguments: %q %d %v", out, calls, err)
	}
}

func TestTheAccountOfACodeIsAskedWithTheCodeOnStdinOnly(t *testing.T) {
	const server, code = "https://a.example", "SECRETCODE"
	found := nodereport.PairingAccount{State: nodereport.CodeValid, Account: "a@example.com"}
	run := func(stdin string, args ...string) (string, int, error) {
		var out bytes.Buffer
		calls := 0
		err := runNodePairAccount(args, strings.NewReader(stdin), &out, func(to, got string) (nodereport.PairingAccount, error) {
			calls++
			if to != server || got != code {
				t.Errorf("asked %q about %q", to, got)
			}
			return found, nil
		})
		return out.String(), calls, err
	}
	if out, _, err := run(code+"\n", "--server", server, "--json"); err != nil || out != `{"state":"valid","account":"a@example.com"}`+"\n" {
		t.Fatalf("%q %v", out, err)
	}
	if out, _, err := run(code, "--server", server); err != nil || out != "Pairing code: This code connects the computer to the account a@example.com. It was not used.\n" {
		t.Fatalf("%q %v", out, err)
	}
	for _, args := range [][]string{nil, {"--server", server, "--code", code}, {"--server", server, code}} {
		if out, calls, err := run(code, args...); err == nil || calls != 0 || out != "" || strings.Contains(err.Error(), code) {
			t.Errorf("%q: %q %d %v", args, out, calls, err)
		}
	}
	if _, calls, err := run("\n", "--server", server, "--json"); err == nil || calls != 0 {
		t.Fatalf("no code: %d %v", calls, err)
	}
	for _, state := range []string{nodereport.CodeRefused, nodereport.CodeUnsupported} {
		found = nodereport.PairingAccount{State: state}
		if out, _, err := run(code, "--server", server, "--json"); err != nil || out != `{"state":"`+state+`","account":""}`+"\n" {
			t.Errorf("%s: %q %v", state, out, err)
		}
		if _, _, err := run(code, "--server", server); err == nil {
			t.Errorf("%s was no error for a person", state)
		}
	}
}
