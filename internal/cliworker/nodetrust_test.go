//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
)

func trustingOnly(calls int32) func(*cliworker.NodeMode, *cliworker.Config) {
	var left atomic.Int32
	left.Store(calls)
	return func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Trust = func(path string) string {
			if left.Add(-1) >= 0 {
				return path
			}
			return ""
		}
	}
}

func TestAProgramThatIsNotTrustedAtTheTimeIsNotStartedAsATurn(t *testing.T) {
	h := newNode(t, trustingOnly(0))
	before, err := os.ReadDir(h.work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.w.StartNode(nspec("t-untrusted", 1, cliworker.Claude, "hi")); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Fatalf("StartNode = %v", err)
	}
	after, err := os.ReadDir(h.work)
	if err != nil || len(after) != len(before) {
		t.Errorf("a working folder was made for a program that was not trusted: %d entries before, %d after (%v)", len(before), len(after), err)
	}
}

func TestAProgramThatStopsBeingTrustedBeforeTheLaunchIsNotStarted(t *testing.T) {
	h := newNode(t, trustingOnly(1))
	if _, err := h.w.StartNode(nspec("t-late", 1, cliworker.Claude, "hi")); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Fatalf("StartNode = %v", err)
	}
	if _, err := h.w.NodeTurnOf(nacct(1), "t-late"); err == nil {
		t.Error("a turn was recorded for a program that was not trusted at the launch")
	}
}

func TestAProgramThatIsNotTrustedAtTheTimeIsNotStartedForALogin(t *testing.T) {
	h := newNode(t, trustingOnly(0))
	if _, err := h.w.NodeStartLogin(context.Background(), nacct(1), cliworker.Claude, ""); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Fatalf("NodeStartLogin = %v", err)
	}
}

func TestAProgramThatIsNotTrustedAtTheTimeIsNotProbedForItsVersion(t *testing.T) {
	h := newNode(t, trustingOnly(0))
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	for cli, info := range health.CLIs {
		if info.Found || info.Version != "" {
			t.Errorf("%s was probed although it was not trusted: %+v", cli, info)
		}
	}
}

func TestTheProgramRunIsTheOneTheTrustCheckReturned(t *testing.T) {
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Trust = func(string) string { return "/nonexistent/checked-program" }
	})
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	for cli, info := range health.CLIs {
		if info.Found {
			t.Errorf("%s was found at its first path, not the checked one", cli)
		}
	}
}

func TestAProgramThatStopsBeingTrustedBeforeItsVersionIsProbedIsNotProbed(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Trust = func(path string) string {
			mu.Lock()
			defer mu.Unlock()
			if seen[path] {
				return ""
			}
			seen[path] = true
			return path
		}
	})
	health, err := h.w.NodeHealth()
	if err != nil {
		t.Fatal(err)
	}
	for cli, info := range health.CLIs {
		if info.Found || info.Version != "" {
			t.Errorf("%s was probed although the check no longer passed at the launch: %+v", cli, info)
		}
	}
}
