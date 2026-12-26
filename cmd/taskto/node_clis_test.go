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
