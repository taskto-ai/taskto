package nodes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestTheFullInstallCountsATurnOnlyWhenTheSignedOutCLIAskedForALoginAsThePersonInTheirHome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	inHome := filepath.Join(home, "Library", "work")
	if err := os.MkdirAll(inHome, 0o755); err != nil {
		t.Fatal(err)
	}
	login := []cliworker.Event{{Type: cliworker.EventNotice}, {Type: cliworker.EventLoginRequired}}
	call := clitest.Call{UID: 501, Prompt: "hello from t1", Dir: inHome}
	if problems := fullInstallTurnProblems(login, []clitest.Call{call}, "hello from t1", 501, home); len(problems) != 0 {
		t.Fatalf("a turn that ran as the person in their home was refused: %v", problems)
	}
	resumed := clitest.Call{UID: 501, Prompt: "hello from t1", Dir: inHome, Args: []string{"--resume", "abc"}, SessionMissing: true}
	if problems := fullInstallTurnProblems(login, []clitest.Call{resumed, call}, "hello from t1", 501, home); len(problems) != 0 {
		t.Fatalf("a refused resume followed by the turn itself was refused: %v", problems)
	}
	found := clitest.Call{UID: 501, Prompt: "hello from t1", Dir: inHome, Args: []string{"--resume", "abc"}}
	if problems := fullInstallTurnProblems(login, []clitest.Call{found, call}, "hello from t1", 501, home); len(problems) == 0 {
		t.Fatal("a resume that found its session followed by a fresh call was accepted")
	}
	other := clitest.Call{UID: 501, Prompt: "hello from t2", Dir: t.TempDir()}
	for name, tc := range map[string]struct {
		events []cliworker.Event
		calls  []clitest.Call
		want   string
	}{
		"text that only says to log in":  {[]cliworker.Event{{Type: cliworker.EventText, Text: "Please run /login"}}, []clitest.Call{call}, "login-required"},
		"no event at all":                {nil, []clitest.Call{call}, "login-required"},
		"another uid":                    {login, []clitest.Call{{UID: 0, Prompt: "hello from t1", Dir: inHome}}, "ran as uid 0"},
		"a folder outside the home":      {login, []clitest.Call{{UID: 501, Prompt: "hello from t1", Dir: os.TempDir()}}, "not in the person's home"},
		"a sibling folder of the home":   {login, []clitest.Call{{UID: 501, Prompt: "hello from t1", Dir: home + "-other"}}, "not in the person's home"},
		"no call with the turn's prompt": {login, []clitest.Call{other}, "recorded 0 calls"},
		"the turn run twice":             {login, []clitest.Call{call, call}, "recorded 2 calls"},
	} {
		problems := fullInstallTurnProblems(tc.events, tc.calls, "hello from t1", 501, home)
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), tc.want) {
			t.Errorf("%s: %v, want a problem with %q", name, problems, tc.want)
		}
	}
}

func TestTheFullInstallStartsEachRoundWithNoNodeStateAndRemovesWhatItMade(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	removeState, err := fullInstallClaimNodeState(home)
	if err != nil {
		t.Fatal(err)
	}
	state := fullInstallNodeState(home)
	if err := os.MkdirAll(filepath.Join(state, "node"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "node", "calls.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fullInstallClaimNodeState(home); err == nil {
		t.Error("a node state that was already there was claimed")
	}
	removeState()
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Errorf("the round's node state was left: %v", err)
	}
	if _, err := fullInstallClaimNodeState(home); err != nil {
		t.Errorf("the next round could not start: %v", err)
	}
}

func TestTheFullInstallCountsTheNodeAsRestartedOnlyOnANewReservationAndANewProcess(t *testing.T) {
	t.Parallel()
	reg := NewRegistry()
	first, _, err := reg.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := reg.Reserve(1, 1, first)
	if err != nil {
		t.Fatal(err)
	}
	if !fullInstallRestarted(first, second, 100, 200) {
		t.Error("a new reservation of a new process was refused")
	}
	for name, got := range map[string]bool{
		"the old reservation again":    fullInstallRestarted(first, first, 100, 200),
		"no reservation":               fullInstallRestarted(first, nil, 100, 200),
		"the same process":             fullInstallRestarted(first, second, 100, 100),
		"no process":                   fullInstallRestarted(first, second, 100, 0),
		"a reservation and no old one": fullInstallRestarted(nil, nil, 100, 200),
	} {
		if got {
			t.Errorf("%s was counted as a restart", name)
		}
	}
}
