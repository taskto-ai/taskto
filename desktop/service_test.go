package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeService = "TASKTO_DESKTOP_SERVICE"

func fakeServiceCommand(word string, note func(string)) int {
	path := os.Getenv(fakeService)
	state, err := os.ReadFile(path)
	if err != nil {
		state = []byte(`{"state":"none","running":[]}`)
	}
	if word == "status" {
		fmt.Println(string(state))
		return 0
	}
	note("remove")
	if strings.Contains(string(state), `"refuses"`) {
		fmt.Fprintln(os.Stderr, "it was left alone")
		return 1
	}
	if strings.Contains(string(state), `"kind"`) {
		fmt.Fprintln(os.Stderr, "work is running")
		return 1
	}
	if os.WriteFile(path, []byte(`{"state":"none","running":[]}`), 0o600) != nil {
		return 1
	}
	return 0
}

func servicePanel(t *testing.T, mode, status string) (panel *Panel, seen func() string) {
	t.Helper()
	dir := t.TempDir()
	file, notes := filepath.Join(dir, "service"), filepath.Join(dir, "seen")
	t.Setenv(fakeService, file)
	t.Setenv(fakeSeen, notes)
	if err := os.WriteFile(file, []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	return testPanel(t, fakeClient(t, mode)), func() string {
		data, _ := os.ReadFile(notes)
		return string(data)
	}
}

func markPaired(t *testing.T, panel *Panel) {
	t.Helper()
	if err := os.MkdirAll(panel.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(panel.stateDir, "credential"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !paired(panel.stateDir) {
		t.Fatal("the fixture is not paired")
	}
}

const (
	userService      = `{"state":"user","active":true,"running":[]}`
	stoppedService   = `{"state":"user","active":false,"running":[]}`
	protectedService = `{"state":"protected","running":[]}`
	busyService      = `{"state":"user","active":true,"running":[{"kind":"turn","name":"claude"}]}`
)

func TestTheServiceStateIsOneOfThree(t *testing.T) {
	for status, want := range map[string]serviceState{userService: serviceUser, protectedService: serviceProtected, `{"state":"none"}`: serviceNone} {
		panel, _ := servicePanel(t, "client", status)
		if found, err := panel.Service(); err != nil || found.State != want {
			t.Fatalf("%s: %+v %v", status, found, err)
		}
	}
	for _, status := range []string{`{"state":"other"}`, `{}`, `none`, ``} {
		panel, _ := servicePanel(t, "client", status)
		if _, err := panel.Service(); !errors.Is(err, errServiceUnknown) {
			t.Fatalf("%q: %v", status, err)
		}
		if panel.Start() == nil {
			t.Fatalf("%q: the client was started", status)
		}
	}
}

func TestTheAppStartsNoClientBesideAService(t *testing.T) {
	for status, want := range map[string]error{userService: errServiceUser, protectedService: errServiceProtected} {
		panel, seen := servicePanel(t, "client", status)
		if err := panel.Start(); !errors.Is(err, want) {
			t.Fatalf("%s: %v", status, err)
		}
		if state, _ := panel.client.snapshot(); state != clientStopped || seen() != "" {
			t.Fatalf("%s: the client is %s, and the app ran %q", status, state, seen())
		}
	}
}

func TestAServiceThatDoesNotRunIsToldApartAndTheMoveFinishesIt(t *testing.T) {
	for status, want := range map[string]Service{
		userService: {serviceUser, true}, stoppedService: {serviceUser, false}, `{"state":"user"}`: {serviceUser, false},
		`{"state":"none","active":true}`: {serviceNone, false},
	} {
		panel, _ := servicePanel(t, "client", status)
		if found, err := panel.Service(); err != nil || found != want {
			t.Fatalf("%s: %+v %v", status, found, err)
		}
	}
	panel, seen := servicePanel(t, "client", stoppedService)
	markPaired(t, panel)
	if err := panel.Start(); !errors.Is(err, errServiceStopped) || seen() != "" {
		t.Fatalf("%v, and the app ran %q", err, seen())
	}
	if view := panel.Overview(); view.Problem != "service_stopped" || view.Client != clientStopped {
		t.Fatalf("nothing runs and the panel says %+v", view)
	}
	if err := panel.MoveFromService(); err != nil {
		t.Fatal(err)
	}
	if view := panel.Overview(); view.Problem != "" || view.Client != clientRunning || seen() != "remove\n" {
		t.Fatalf("after the move the panel says %+v, and the app ran %q", view, seen())
	}
}

func TestTheOverviewKeepsWhyTheClientDidNotStart(t *testing.T) {
	for status, want := range map[string]string{userService: "service_user", protectedService: "service_protected", `nonsense`: "service_unknown"} {
		panel, _ := servicePanel(t, "client", status)
		if panel.Overview().Problem != "" {
			t.Fatalf("%s: a problem before any start", status)
		}
		if panel.Start() == nil || panel.Overview().Problem != want {
			t.Fatalf("%s: the panel says %q, want %q", status, panel.Overview().Problem, want)
		}
		if panel.Stop(); panel.Overview().Problem != "" {
			t.Fatalf("%s: the problem outlived a stop", status)
		}
	}
	panel := testPanel(t, newLocalClient(filepath.Join(t.TempDir(), "missing"), nil))
	if panel.Start() == nil || panel.Overview().Problem == "" {
		t.Fatal("a program that is missing is not told")
	}
}

func TestPairingBesideAServiceShowsThePhraseAndStartsNoClient(t *testing.T) {
	panel, _ := servicePanel(t, "client", userService)
	phrase, err := panel.Pair("https://taskto.example.com", testCode)
	if err != nil || phrase != "one two three" {
		t.Fatalf("%q %v", phrase, err)
	}
	if state, _ := panel.client.snapshot(); state != clientStopped {
		t.Fatalf("the client is %s", state)
	}
}

func TestMovingRemovesTheServiceAndStartsTheAppsClient(t *testing.T) {
	panel, seen := servicePanel(t, "client", userService)
	markPaired(t, panel)
	for range 2 {
		if err := panel.MoveFromService(); err != nil {
			t.Fatal(err)
		}
		if state, _ := panel.client.snapshot(); state != clientRunning || seen() != "remove\n" {
			t.Fatalf("the client is %s, and the app ran %q", state, seen())
		}
	}
}

func TestMovingAnUnpairedComputerStartsNothing(t *testing.T) {
	panel, seen := servicePanel(t, "client", userService)
	if err := panel.MoveFromService(); err != nil {
		t.Fatal(err)
	}
	if state, _ := panel.client.snapshot(); state != clientStopped || seen() != "remove\n" {
		t.Fatalf("the client is %s, and the app ran %q", state, seen())
	}
}

func TestAMoveThatIsRefusedStartsNoClient(t *testing.T) {
	for status, want := range map[string]struct{ says, ran string }{
		protectedService: {"service_protected", ""},
		busyService:      {"work_running", "remove\n"},
		`{"state":"user","running":[],"note":"refuses"}`: {"it was left alone", "remove\n"},
	} {
		panel, seen := servicePanel(t, "client", status)
		markPaired(t, panel)
		if err := panel.MoveFromService(); err == nil || err.Error() != want.says {
			t.Fatalf("%s: %v", status, err)
		}
		if state, _ := panel.client.snapshot(); state != clientStopped || seen() != want.ran {
			t.Fatalf("%s: the client is %s, and the app ran %q", status, state, seen())
		}
	}
}

func TestTheMoveNeverCutsOffTheAppsOwnWork(t *testing.T) {
	panel, seen := servicePanel(t, "working", userService)
	if err := panel.client.start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client told what it runs", func() bool { return panel.client.doing() != nil })
	if err := panel.MoveFromService(); !errors.Is(err, errWorkRunning) {
		t.Fatal(err)
	}
	if state, _ := panel.client.snapshot(); state != clientRunning || seen() != "" {
		t.Fatalf("the client is %s, and the app ran %q", state, seen())
	}
}
