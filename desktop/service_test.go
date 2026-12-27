package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeService = "TASKTO_DESKTOP_SERVICE"

func fakeServiceCommand(word string, note func(string)) int {
	path := os.Getenv(fakeService)
	state, err := os.ReadFile(path)
	if err != nil {
		state = []byte(noService)
	}
	if word == "status" {
		fmt.Println(string(state))
		return 0
	}
	note("remove")
	if why, fails := os.LookupEnv(fakeFail); fails {
		fmt.Fprint(os.Stderr, why)
		return 1
	}
	if strings.Contains(string(state), `"kind"`) {
		fmt.Fprintln(os.Stderr, "work is running")
		return 1
	}
	if os.WriteFile(path, []byte(noService), 0o600) != nil {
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

func writeService(t *testing.T, status string) {
	t.Helper()
	next := os.Getenv(fakeService) + ".next"
	if err := os.WriteFile(next, []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the service's state was replaced", func() bool { return os.Rename(next, os.Getenv(fakeService)) == nil })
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
	noService        = `{"state":"none","active":false,"running":[]}`
	userService      = `{"state":"user","active":true,"running":[]}`
	stoppedService   = `{"state":"user","active":false,"running":[]}`
	protectedService = `{"state":"protected","active":false,"running":[]}`
	busyService      = `{"state":"user","active":true,"running":[{"kind":"turn","name":"claude"}]}`
)

func TestTheServiceStateIsOneOfThree(t *testing.T) {
	for status, want := range map[string]serviceState{userService: serviceUser, protectedService: serviceProtected, noService: serviceNone} {
		panel, _ := servicePanel(t, "client", status)
		if found, err := panel.Service(); err != nil || found.State != want {
			t.Fatalf("%s: %+v %v", status, found, err)
		}
	}
	for _, status := range []string{`{"state":"other"}`, `{}`, `{"state":"user"}`, `{"state":"user","active":true,"running":[],"note":"x"}`, `{"state":"none","active":true,"running":[]}`, `none`, ``} {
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
		userService: {serviceUser, true}, stoppedService: {serviceUser, false}, noService: {serviceNone, false},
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
		if panel.Stop(false); panel.Overview().Problem != "" {
			t.Fatalf("%s: the problem outlived a stop", status)
		}
	}
	panel := testPanel(t, newLocalClient(filepath.Join(t.TempDir(), "missing"), func() {}))
	if panel.Start() == nil || panel.Overview().Problem == "" {
		t.Fatal("a program that is missing is not told")
	}
}

func TestPairingBesideAServiceShowsThePhraseAndStartsNoClient(t *testing.T) {
	for status, want := range map[string]string{userService: "service_user", stoppedService: "service_stopped", protectedService: "service_protected"} {
		for _, unsaved := range []bool{false, true} {
			panel, seen := servicePanel(t, "client", status)
			t.Setenv(fakeSays, `{"phrase":"one two three"}`)
			if unsaved {
				if err := os.WriteFile(filepath.Dir(panel.settings.path), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := panel.Pair("https://taskto.example.com", testCode); err != nil || got.Phrase != "one two three" {
				t.Fatalf("%s: %+v %v", want, got, err)
			}
			view := panel.Overview()
			if view.Client != clientStopped || view.Problem != want || view.Server != "https://taskto.example.com" || strings.Contains(seen(), "remove") {
				t.Fatalf("%s: %+v, and the app ran %q", want, view, seen())
			}
			left := ""
			if unsaved {
				left = "not_saved"
			}
			if panel.Stop(false); panel.Overview().Problem != left {
				t.Fatalf("%s: then the panel says %q, want %q", want, panel.Overview().Problem, left)
			}
		}
	}
}

func TestARefusedStartIsShownBeforeAnOlderFault(t *testing.T) {
	panel, _ := servicePanel(t, "refuses", noService)
	if err := panel.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client failed", inState(panel.client, clientFailed))
	if problem := panel.Overview().Problem; !strings.Contains(problem, "act as root") {
		t.Fatalf("%q", problem)
	}
	writeService(t, userService)
	if panel.Start() == nil || panel.Overview().Problem != "service_user" {
		t.Fatalf("%+v", panel.Overview())
	}
}

func TestTheProblemFollowsTheServiceItNames(t *testing.T) {
	panel, _ := servicePanel(t, "client", stoppedService)
	markPaired(t, panel)
	if err := panel.begin(); !errors.Is(err, errServiceStopped) {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); panel.followService(ctx, time.Millisecond) }()
	for _, c := range []struct{ status, problem string }{{userService, "service_user"}, {noService, ""}} {
		writeService(t, c.status)
		eventually(t, "the problem became "+c.problem, func() bool { return panel.Overview().Problem == c.problem })
	}
	stop()
	<-ended
	if state, _ := panel.client.snapshot(); state != clientStopped {
		t.Fatalf("looking at the service left the client %s", state)
	}
}

func TestLaunchAndTheTrayStartOnlyThroughThePanel(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if starts := strings.Count(string(data), "client.start"); starts > 0 && (file != "service.go" || starts != 1) {
			t.Errorf("%s starts the client without asking about the service", file)
		}
		code.Write(data)
	}
	for _, start := range []string{"go orShow(d.beginClient, d.showPanelUnlessTaskto)", "go orShow(d.panel.Start, d.showPanel)"} {
		if strings.Count(code.String(), start) != 1 {
			t.Errorf("%q is gone, so a refused start is not shown", start)
		}
	}
}

func TestARefusedStartOpensThePanel(t *testing.T) {
	for status, want := range map[string]int{noService: 0, userService: 1, stoppedService: 1, protectedService: 1} {
		panel, _ := servicePanel(t, "client", status)
		shown := 0
		if orShow(panel.begin, func() { shown++ }); shown != 0 {
			t.Fatalf("%s: an unpaired computer has nothing to start", status)
		}
		markPaired(t, panel)
		if orShow(panel.begin, func() { shown++ }); shown != want {
			t.Fatalf("%s: launch showed the panel %d times", status, shown)
		}
		if orShow(panel.Start, func() { shown++ }); shown != 2*want {
			t.Fatalf("%s: the tray showed the panel %d times", status, shown)
		}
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
	if left := panel.beside().service.State; left != serviceNone {
		t.Fatalf("after the move the tray still tells of a service: %s", left)
	}
}

func TestAMoveThatIsRefusedStartsNoClient(t *testing.T) {
	for status, want := range map[string]struct{ says, ran string }{
		protectedService: {"service_protected", ""},
		busyService:      {"work_running", "remove\n"},
		stoppedService:   {"it was left alone", "remove\n"},
	} {
		panel, seen := servicePanel(t, "client", status)
		if status == stoppedService {
			t.Setenv(fakeFail, want.says)
		}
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
