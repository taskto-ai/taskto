//go:build linux || darwin

package nodes

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

const refusedKickstart = `launchctl failed: exit status 1: Could not kickstart service "ai.taskto.node": 1: Operation not permitted`

func launchdBackendAnswering(t *testing.T, kickstart func(attempt int) error) (launchdBackend, *fakeTool) {
	t.Helper()
	old := kickstartPause
	kickstartPause = time.Millisecond
	t.Cleanup(func() { kickstartPause = old })
	attempt := 0
	tool := &fakeTool{reply: func(call string) (string, error) {
		switch {
		case strings.HasPrefix(call, "launchctl print gui/501/"):
			return "", errors.New("launchctl failed: exit status 113")
		case strings.HasPrefix(call, "launchctl kickstart"):
			attempt++
			return "", kickstart(attempt)
		}
		return "", nil
	}}
	return launchdBackend{tool: tool.run, uid: 501, plist: "/agents/ai.taskto.node.plist"}, tool
}

func kickstarts(tool *fakeTool) int {
	n := 0
	for _, call := range tool.calls {
		if strings.HasPrefix(call, "launchctl kickstart") {
			n++
		}
	}
	return n
}

func TestAKickstartRefusedJustAfterTheBootstrapIsTriedAgain(t *testing.T) {
	b, tool := launchdBackendAnswering(t, func(attempt int) error {
		if attempt <= 3 {
			return errors.New(refusedKickstart)
		}
		return nil
	})
	if err := b.start(io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := kickstarts(tool); got != 4 {
		t.Fatalf("%d kickstarts, want 4: %v", got, tool.calls)
	}
}

func TestAKickstartRefusedEveryTimeFailsAfterTheLastAttempt(t *testing.T) {
	b, tool := launchdBackendAnswering(t, func(int) error { return errors.New(refusedKickstart) })
	err := b.start(io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("a refusal that never ended was hidden: %v", err)
	}
	if got := kickstarts(tool); got != kickstartAttempts {
		t.Fatalf("%d kickstarts, want %d", got, kickstartAttempts)
	}
}

func TestAKickstartThatFailsForAnotherReasonIsNotTriedAgain(t *testing.T) {
	for name, text := range map[string]string{
		"another failure":                       `launchctl failed: exit status 1: Could not kickstart service "ai.taskto.node": 113: Could not find service`,
		"a refusal of another command":          `launchctl failed: exit status 1: Could not bootstrap service: 1: Operation not permitted`,
		"a failure that is not launchctl's own": `the program could not be started`,
	} {
		t.Run(name, func(t *testing.T) {
			b, tool := launchdBackendAnswering(t, func(int) error { return errors.New(text) })
			if err := b.start(io.Discard); err == nil || err.Error() != text {
				t.Fatalf("got %v", err)
			}
			if got := kickstarts(tool); got != 1 {
				t.Fatalf("%d kickstarts, want 1", got)
			}
		})
	}
}
