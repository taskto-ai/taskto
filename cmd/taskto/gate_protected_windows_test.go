package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodereport"

	"taskto.ai/taskto/internal/wininstall"
)

type protectedCalls struct {
	steps []string
}

func (c *protectedCalls) node(present bool, failure error) protectedNode {
	step := func(name string) error {
		c.steps = append(c.steps, name)
		return failure
	}
	return protectedNode{
		present:   func() (bool, error) { return present, nil },
		install:   func(context.Context) error { return step("install") },
		uninstall: func(context.Context) error { return step("uninstall") },
		update:    func(_ context.Context, v string) error { return step("update " + v) },
		doctor:    func(io.Writer) error { return step("doctor") },
		supervise: func() error { return step("supervise") },
		pair: func(server, code, name string, _ func(string)) error {
			return step("pair " + server + " " + code + " " + name)
		},
		out:     &bytes.Buffer{},
		version: "v1.2.3",
	}
}

func TestProtectedInstallIsChosenByItsFlagAndSaysWhatItCosts(t *testing.T) {
	var calls protectedCalls
	node := calls.node(false, nil)
	handled, err := node.route([]string{"install", "--protected"})
	if !handled || err != nil || len(calls.steps) != 1 || calls.steps[0] != "install" {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
	text := node.out.(*bytes.Buffer).String()
	for _, want := range []string{"only while you are signed in", "without a prompt", "hidden account"} {
		if !strings.Contains(text, want) {
			t.Errorf("the consent text lacks %q: %q", want, text)
		}
	}
	for _, args := range [][]string{{"install"}, {"install", "--user"}, {"install", "--protected", "extra"}} {
		calls = protectedCalls{}
		node = calls.node(false, nil)
		if handled, err := node.route(args); handled || err != nil || len(calls.steps) != 0 {
			t.Errorf("%q: handled %v, err %v, steps %v", args, handled, err, calls.steps)
		}
	}
}

func TestTheProtectedInstallAndDoctorSayTheyRunNoAgentYet(t *testing.T) {
	failure := errors.New("a check failed")
	for _, c := range []struct {
		name    string
		args    []string
		present bool
		failure error
	}{
		{"install", []string{"install", "--protected"}, false, nil},
		{"install", []string{"install", "--protected"}, false, failure},
		{"doctor", []string{"doctor"}, true, nil},
		{"doctor", []string{"doctor"}, true, failure},
	} {
		var calls protectedCalls
		node := calls.node(c.present, c.failure)
		node.elevated = func() bool { return true }
		handled, err := node.route(c.args)
		if !handled || !errors.Is(err, c.failure) || len(calls.steps) != 1 {
			t.Fatalf("%s: handled %v, err %v, steps %v", c.name, handled, err, calls.steps)
		}
		if text := node.out.(*bytes.Buffer).String(); strings.Count(text, protectedLimit+"\n") != 1 {
			t.Errorf("%s does not say once that it runs no agent: %q", c.name, text)
		}
	}
}

func TestProtectedInstallFailureIsReturned(t *testing.T) {
	failure := errors.New("refused")
	var calls protectedCalls
	if handled, err := calls.node(false, failure).route([]string{"install", "--protected"}); !handled || !errors.Is(err, failure) {
		t.Fatalf("handled %v, err %v", handled, err)
	}
}

func TestTheProtectedCommandsRunOnlyWhereAProtectedInstallExists(t *testing.T) {
	for _, args := range [][]string{{"uninstall"}, {"update"}, {"doctor"}, {"serve"}, {"pair"}} {
		var calls protectedCalls
		if handled, err := calls.node(false, nil).route(args); handled || err != nil || len(calls.steps) != 0 {
			t.Errorf("%q with no protected install: handled %v, err %v, steps %v", args, handled, err, calls.steps)
		}
	}
	want := map[string]string{"uninstall": "uninstall", "update": "update v1.2.3", "doctor": "doctor"}
	for name, step := range want {
		var calls protectedCalls
		handled, err := calls.node(true, nil).route([]string{name})
		if !handled || err != nil || len(calls.steps) != 1 || calls.steps[0] != step {
			t.Errorf("%s: handled %v, err %v, steps %v", name, handled, err, calls.steps)
		}
	}
	for _, args := range [][]string{{"uninstall", "--forget"}, {"update", "--check"}, {"doctor", "--other"}} {
		var calls protectedCalls
		if handled, err := calls.node(true, nil).route(args); !handled || err == nil || len(calls.steps) != 0 {
			t.Errorf("%q: handled %v, err %v, steps %v", args, handled, err, calls.steps)
		}
	}
}

func TestTheProtectedDoctorAnswersInJSON(t *testing.T) {
	var calls protectedCalls
	node := calls.node(true, nil)
	failure := errors.New("some checks failed")
	node.doctor = func(out io.Writer) error {
		_, _ = io.WriteString(out, "ok windows\nneeds-admin install-ready\nfailed program\n")
		return failure
	}
	handled, err := node.route([]string{"doctor", "--json"})
	if !handled || !errors.Is(err, failure) {
		t.Fatalf("handled %v, err %v", handled, err)
	}
	report, err := nodereport.Read[nodereport.Doctor](node.out.(*bytes.Buffer).String())
	if err != nil || report.OK || len(report.Checks) != 3 || report.Checks[1].Code != "install" || report.Checks[1].Note == "" || report.Checks[2].Fix == "" || report.Status.State != "not-checked" {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestAnUnreadablePresenceStopsTheCommand(t *testing.T) {
	failure := errors.New("unreadable")
	var calls protectedCalls
	node := calls.node(true, nil)
	node.present = func() (bool, error) { return false, failure }
	if handled, err := node.route([]string{"uninstall"}); !handled || !errors.Is(err, failure) || len(calls.steps) != 0 {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
}

func TestSuperviseTakesNoArguments(t *testing.T) {
	var calls protectedCalls
	node := calls.node(false, nil)
	if handled, err := node.route([]string{"supervise", "extra"}); !handled || err == nil || len(calls.steps) != 0 {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
	if handled, err := node.route([]string{"supervise"}); !handled || err != nil || len(calls.steps) != 1 {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
}

func TestAPlainInstallIsPerUserAndAnElevatedOneMakesNothing(t *testing.T) {
	for _, c := range []struct {
		name     string
		args     []string
		elevated bool
		present  bool
		steps    int
		want     error
	}{
		{"plain", []string{"install"}, false, false, 0, nil},
		{"user", []string{"install", "--user"}, false, false, 0, nil},
		{"plain elevated", []string{"install"}, true, false, 0, errElevatedInstall},
		{"user elevated", []string{"install", "--user"}, true, false, 0, errElevatedInstall},
		{"protected elevated", []string{"install", "--protected"}, true, false, 1, nil},
		{"plain beside a protected install", []string{"install"}, false, true, 0, errProtectedExists},
		{"user beside a protected install", []string{"install", "--user"}, false, true, 0, errProtectedExists},
		{"plain elevated beside a protected install", []string{"install"}, true, true, 0, errProtectedExists},
		{"user elevated beside a protected install", []string{"install", "--user"}, true, true, 0, errProtectedExists},
		{"unknown flag", []string{"install", "--other"}, true, true, 0, nil},
		{"both flags", []string{"install", "--protected", "--user"}, true, true, 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls protectedCalls
			node := calls.node(c.present, nil)
			node.elevated = func() bool { return c.elevated }
			handled, err := node.route(c.args)
			if handled != (c.want != nil || c.steps == 1) || !errors.Is(err, c.want) || len(calls.steps) != c.steps {
				t.Errorf("handled %v, err %v, steps %v", handled, err, calls.steps)
			}
			if c.steps == 0 && node.out.(*bytes.Buffer).Len() != 0 {
				t.Errorf("printed %q", node.out)
			}
		})
	}
}

func TestAPlainInstallStopsWhenTheProtectedInstallCannotBeRead(t *testing.T) {
	failure := errors.New("unreadable")
	var calls protectedCalls
	node := calls.node(false, nil)
	node.present = func() (bool, error) { return false, failure }
	if handled, err := node.route([]string{"install"}); !handled || !errors.Is(err, failure) || len(calls.steps) != 0 {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
}

func TestUserInstallFlagIsAcceptedByTheUserModeCommand(t *testing.T) {
	if err := runNodeGate([]string{"install", "--user", "extra"}); err == nil || !strings.Contains(err.Error(), "--user | --protected") {
		t.Fatal(err)
	}
}

func TestPairGoesThroughTheProtectedInstall(t *testing.T) {
	var calls protectedCalls
	elevated := func() protectedNode {
		node := calls.node(true, nil)
		node.elevated = func() bool { return true }
		return node
	}
	handled, err := elevated().route([]string{"pair", "--server", "https://example.test", "--code", "ABCDE", "--name", "desk"})
	if !handled || err != nil || len(calls.steps) != 1 || calls.steps[0] != "pair https://example.test ABCDE desk" {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
	calls = protectedCalls{}
	if handled, err := elevated().route([]string{"pair"}); !handled || err == nil || len(calls.steps) != 0 {
		t.Fatalf("handled %v, err %v, steps %v", handled, err, calls.steps)
	}
}

func TestControlHandlerSeparatesAStatusQueryFromAPairingFrame(t *testing.T) {
	handle := controlHandler(
		func(_ context.Context, request []byte) []byte { return append([]byte("pair:"), request...) },
		func(request []byte) ([]byte, bool) { return []byte("status"), len(request) == 1 && request[0] == 'S' },
	)
	if got := handle(context.Background(), []byte{'S'}); string(got) != "status" {
		t.Fatalf("%q", got)
	}
	for _, request := range [][]byte{{0, 0, 0, 1, 'S'}, {'S', 0}, {'s'}} {
		if got := handle(context.Background(), request); string(got) != "pair:"+string(request) {
			t.Errorf("%q: %q", request, got)
		}
	}
}

func TestAnUnelevatedPairRefusesBeforeAskingForTheCode(t *testing.T) {
	var calls protectedCalls
	node := calls.node(true, nil)
	node.elevated = func() bool { return false }
	handled, err := node.route([]string{"pair", "--server", "https://example.test"})
	if !handled || !errors.Is(err, wininstall.ErrPairNeedsAdmin) || len(calls.steps) != 0 || node.out.(*bytes.Buffer).Len() != 0 {
		t.Fatalf("handled %v, err %v, steps %v, output %q", handled, err, calls.steps, node.out)
	}
}

func TestAProtectedInstallRefusesWhileAUserModeInstallExistsAndChangesNothing(t *testing.T) {
	for _, args := range [][]string{{"install", "--protected"}} {
		var calls protectedCalls
		node := calls.node(false, nil)
		node.userMode = func() (bool, error) { return true, nil }
		handled, err := node.route(args)
		if !handled || !errors.Is(err, errUserModeExists) || len(calls.steps) != 0 || node.out.(*bytes.Buffer).Len() != 0 {
			t.Errorf("%v: handled %v, err %v, steps %v", args, handled, err, calls.steps)
		}
		failure := errors.New("unreadable")
		node.userMode = func() (bool, error) { return false, failure }
		if handled, err := node.route(args); !handled || !errors.Is(err, failure) || len(calls.steps) != 0 {
			t.Errorf("%v: an unreadable state must stop the install: %v %v", args, handled, err)
		}
		node.userMode = func() (bool, error) { return false, nil }
		if handled, err := node.route(args); !handled || err != nil || len(calls.steps) != 1 {
			t.Errorf("%v: %v %v %v", args, handled, err, calls.steps)
		}
	}
}
