package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutineChecksAreWiredBeforeTheAgentCanCallThem(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	agent := bytes.Index(src, []byte("agent, err = startAgent("))
	for _, call := range []string{"routineSvc.SetPolicy(", "routineSvc.SetLoginCheck(", "routineSvc.SetCodingLogins(", "routineSvc.SetWaits(", "routineSvc.SetLimits(", "routineSvc.SetSpaces(", "cliAccounts.SetUnattended("} {
		if at := bytes.Index(src, []byte(call)); at < 0 || agent < 0 || at > agent {
			t.Errorf("%s) is not called before the agent starts", call)
		}
	}
	if !bytes.Contains(src, []byte("routineSvc.Maintain(endedCtx, ")) {
		t.Error("nothing forgets what expired runs had asked")
	}
}

func TestEveryKindOfUnattendedTurnIsRegisteredInOneCall(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(src)) {
			if strings.Contains(line, ".SetUnattended(") {
				calls = append(calls, strings.TrimSpace(line))
			}
		}
	}
	if len(calls) != 1 {
		t.Fatalf("each call replaces the kinds of the one before, so there must be one: %q", calls)
	}
	for _, kind := range []string{"routineSvc.Turns()", "convs.ChildTurns()"} {
		if !strings.Contains(calls[0], kind) {
			t.Errorf("%s doesn't register %s", calls[0], kind)
		}
	}
}
