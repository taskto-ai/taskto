//go:build linux || darwin

package main

import (
	"strings"
	"testing"
)

func TestNodeServeTakesOnlyTheBrowserAndCLIFlags(t *testing.T) {
	for _, args := range [][]string{{"--bogus"}, {"extra"}, {"--chrome", "relative/chrome"}, {"--chrome", "/a", "--chrome", "/b"}, {"--workdir", ""}} {
		if _, err := parseNodeFlags("serve", args); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	_, err := parseNodeFlags("serve", []string{"--bogus"})
	if err == nil || !strings.Contains(err.Error(), "taskto node serve") {
		t.Errorf("usage names the wrong command: %v", err)
	}
	if opts, err := parseNodeFlags("serve", []string{"--allow-lan", "--allow-unprompted"}); err != nil || !opts.AllowLAN || !opts.AllowUnprompted || !opts.UnpromptedGiven {
		t.Errorf("flags: %+v %v", opts, err)
	}
}

func TestNodeServeAndPairAsThePersonAreNotTheProtectedCommands(t *testing.T) {
	err := runNodeGate([]string{"pair"})
	if err == nil || !strings.Contains(err.Error(), "taskto node pair") {
		t.Fatalf("pair without a server: %v", err)
	}
	if err := runNodeGate([]string{"serve", "extra"}); err == nil || !strings.Contains(err.Error(), "taskto node serve") {
		t.Fatalf("serve with an argument: %v", err)
	}
}
