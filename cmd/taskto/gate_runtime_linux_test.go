package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

type pairCall struct{ server, code, name string }

func runPairCommand(t *testing.T, args []string, stdin string, hostname func() (string, error)) (pairCall, int, string, error) {
	t.Helper()
	var out bytes.Buffer
	var got pairCall
	calls := 0
	err := runNodePair(args, strings.NewReader(stdin), &out, hostname, func(server, code, name string, say func(string)) error {
		calls++
		got = pairCall{server, code, name}
		say("done")
		return nil
	})
	return got, calls, out.String(), err
}

func host() (string, error) { return "laptop", nil }

func TestNodePairTakesTheCodeFromTheFlagOrFromStandardInput(t *testing.T) {
	got, calls, out, err := runPairCommand(t, []string{"--server", "https://taskto.example", "--code", "ABCD", "--name", "desk"}, "", host)
	if err != nil || calls != 1 || got != (pairCall{"https://taskto.example", "ABCD", "desk"}) || !strings.Contains(out, "done") || strings.Contains(out, "Pairing code") {
		t.Fatalf("%+v %d %q %v", got, calls, out, err)
	}
	got, calls, out, err = runPairCommand(t, []string{"--server", "https://taskto.example"}, "  WXYZ\n", host)
	if err != nil || calls != 1 || got != (pairCall{"https://taskto.example", "WXYZ", "laptop"}) || !strings.Contains(out, "Pairing code: ") {
		t.Fatalf("stdin: %+v %d %q %v", got, calls, out, err)
	}
	if got, calls, _, err = runPairCommand(t, []string{"--server", "https://taskto.example"}, "LAST", host); err != nil || calls != 1 || got.code != "LAST" {
		t.Fatalf("a last line with no newline: %+v %d %v", got, calls, err)
	}
}

func TestNodePairRefusesWhatItCannotPair(t *testing.T) {
	for name, tc := range map[string]struct {
		args  []string
		stdin string
		host  func() (string, error)
	}{
		"no server":        {[]string{"--code", "ABCD"}, "", host},
		"unknown flag":     {[]string{"--server", "https://a.example", "--token", "x"}, "", host},
		"positional":       {[]string{"--server", "https://a.example", "extra"}, "", host},
		"no code anywhere": {[]string{"--server", "https://a.example"}, "", host},
		"blank code":       {[]string{"--server", "https://a.example"}, "  \n", host},
		"unknown name":     {[]string{"--server", "https://a.example", "--code", "ABCD"}, "", func() (string, error) { return "", errors.New("no") }},
	} {
		if _, calls, _, err := runPairCommand(t, tc.args, tc.stdin, tc.host); err == nil || calls != 0 {
			t.Errorf("%s: %v %d", name, err, calls)
		}
	}
}

func TestNodePairNeverEchoesTheCodeInItsErrors(t *testing.T) {
	var out bytes.Buffer
	err := runNodePair([]string{"--server", "https://a.example", "--code", "SECRETCODE"}, strings.NewReader(""), &out, host, func(string, string, string, func(string)) error { return errors.New("the server refused the code") })
	if err == nil || strings.Contains(err.Error(), "SECRETCODE") || strings.Contains(out.String(), "SECRETCODE") {
		t.Fatalf("%v %q", err, out.String())
	}
}

func TestNodePairKeepsFlagDiagnosticsOffTheTerminal(t *testing.T) {
	var out bytes.Buffer
	err := runNodePair([]string{"--server", "https://a.example", "--SECRETCODE"}, strings.NewReader(""), &out, host, func(string, string, string, func(string)) error { return nil })
	if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "SECRETCODE") {
		t.Fatalf("%v %q", err, out.String())
	}
}
