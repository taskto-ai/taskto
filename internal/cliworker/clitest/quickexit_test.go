//go:build unix

package clitest

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	Main()
	os.Exit(m.Run())
}

func runFakeTurn(t *testing.T, env []string) ([]Call, time.Duration) {
	t.Helper()
	bins := Install(t, t.TempDir())
	config := t.TempDir()
	SignIn(t, "claude", config)
	cmd := exec.Command(bins["claude"], "-p", "--output-format", "stream-json", "--session-id", "s1")
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + config}, env...)
	cmd.Stdin = strings.NewReader("hello")
	start := time.Now()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("the fake CLI failed: %v\n%s", err, out)
	}
	return Calls(t, config), elapsed
}

func TestAChildOfARaceBuildExitsWithoutTheRaceRuntimesPause(t *testing.T) {
	calls, elapsed := runFakeTurn(t, nil)
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if elapsed > 900*time.Millisecond {
		t.Errorf("the child took %v: the race runtime's pause at exit (%s) was not switched off", elapsed, raceSleepFlag)
	}
}

func TestAChildThatWasStartedAgainSeesNoneOfTheRaceSettings(t *testing.T) {
	calls, _ := runFakeTurn(t, nil)
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	for _, kv := range calls[0].Env {
		if strings.HasPrefix(kv, raceVar+"=") || strings.HasPrefix(kv, reexecVar+"=") {
			t.Errorf("the CLI's environment holds %q", kv)
		}
	}
}

func TestAChildKeepsTheRaceSettingsItWasGiven(t *testing.T) {
	calls, elapsed := runFakeTurn(t, []string{raceVar + "=" + raceSleepFlag + "=0 halt_on_error=1"})
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if elapsed > 900*time.Millisecond {
		t.Errorf("the child took %v", elapsed)
	}
	var kept bool
	for _, kv := range calls[0].Env {
		kept = kept || kv == raceVar+"="+raceSleepFlag+"=0 halt_on_error=1"
	}
	if !kept {
		t.Errorf("the settings the caller gave were not passed on: %v", calls[0].Env)
	}
}
