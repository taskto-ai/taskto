package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	noRules       = `{"state":"none","list":"","rules":[],"defaults":[],"docker":false,"reasons":[]}`
	rulesTemplate = `{"state":%q,"list":%q,"rules":["(root) /usr/bin/resolvectl"],"defaults":[],"docker":true,"reasons":[]}`
)

var testMark = strings.Repeat("a", 64)

func fakeSudoRules(args []string, note func(string)) int {
	if len(args) > 0 && args[0] == "accept" {
		note(strings.Join(args, " "))
		if why, fails := os.LookupEnv(fakeFail); fails {
			fmt.Fprint(os.Stderr, why)
			return 1
		}
		return 0
	}
	says, set := os.LookupEnv(fakeRules)
	if !set {
		says = noRules
	}
	fmt.Println(says)
	return 0
}

func skipWithoutSudo(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no sudo rules")
	}
}

func TestThePanelReadsTheSudoRules(t *testing.T) {
	skipWithoutSudo(t)
	panel, _ := says(t, "")
	t.Setenv(fakeRules, fmt.Sprintf(rulesTemplate, "new", testMark))
	found, err := panel.SudoRules()
	if err != nil || found.State != "new" || found.List != testMark || !found.Docker || !slices.Equal(found.Rules, []string{"(root) /usr/bin/resolvectl"}) {
		t.Fatalf("%+v %v", found, err)
	}
	t.Setenv(fakeRules, `{"state":"new"}`)
	if _, err := panel.SudoRules(); !errors.Is(err, errReply) {
		t.Fatalf("an answer without its rules was shown: %v", err)
	}
}

func TestPairingWaitsForTheRulesAndKeepsTheOffer(t *testing.T) {
	skipWithoutSudo(t)
	for _, state := range []string{"new", "changed"} {
		panel, seen := says(t, `{"phrase":"one two three"}`+"\n")
		t.Setenv(fakeRules, fmt.Sprintf(rulesTemplate, state, testMark))
		panel.offer(pairLink{Server: "https://a.example", Code: testCode})
		offer := whoseIs(t, panel, `{"state":"valid","account":"ana@a.example"}`).Offer
		if _, err := panel.AcceptPairing(offer); !errors.Is(err, errSudoRules) {
			t.Fatalf("%s: %v", state, err)
		}
		if _, err := panel.Pair("https://a.example", testCode); !errors.Is(err, errSudoRules) {
			t.Fatalf("%s: %v", state, err)
		}
		if seen() != askedCode {
			t.Fatalf("%s: the code was used: %q", state, seen())
		}
		t.Setenv(fakeRules, fmt.Sprintf(rulesTemplate, "accepted", testMark))
		if _, err := panel.AcceptPairing(offer); err != nil {
			t.Fatalf("%s: the offer was lost: %v", state, err)
		}
		panel.Stop(false)
	}
}

func TestAcceptingTheRulesStopsTheClientFirstAndStartsItAgain(t *testing.T) {
	skipWithoutSudo(t)
	panel, seen := says(t, "")
	if err := panel.AcceptSudoRules(testMark, false); err != nil || seen() != "accept --list "+testMark+"\n" {
		t.Fatalf("%v, and it ran %q", err, seen())
	}
	if state, _ := panel.client.snapshot(); state != clientStopped {
		t.Fatalf("a computer that is not paired started: %s", state)
	}
	if err := os.WriteFile(filepath.Join(panel.stateDir, "credential"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeFail, "the list changed while you read it")
	if err := panel.AcceptSudoRules(testMark, false); err == nil || panel.Overview().Client != clientStopped {
		t.Fatalf("%v, %s", err, panel.Overview().Client)
	}
	if err := os.Unsetenv(fakeFail); err != nil {
		t.Fatal(err)
	}
	if err := panel.AcceptSudoRules(testMark, false); err != nil || panel.Overview().Client != clientRunning {
		t.Fatalf("%v, %s", err, panel.Overview().Client)
	}
	if err := panel.AcceptSudoRules(testMark, false); err != nil || panel.Overview().Client != clientRunning {
		t.Fatalf("beside a running client: %v, %s", err, panel.Overview().Client)
	}
	if _, log := panel.client.snapshot(); !slices.Contains(log, "bye") {
		t.Fatalf("the client was not stopped before the list was accepted: %q", log)
	}
	panel.Stop(false)
}
