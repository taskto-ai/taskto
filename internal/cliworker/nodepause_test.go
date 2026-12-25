//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
)

func pausableNode(t *testing.T) (*nodeAPI, *atomic.Bool) {
	t.Helper()
	engine, paused := inProcessEngine(t), &atomic.Bool{}
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Jobs, m.Paused = engine, paused.Load })
	return newNodeAPI(t, h), paused
}

func (n *nodeAPI) kinds() []nodeactivity.Kind {
	var kinds []nodeactivity.Kind
	for _, item := range n.h.w.Activity(1) {
		kinds = append(kinds, item.Kind)
	}
	slices.Sort(kinds)
	return kinds
}

func TestAPausedComputerStartsNoTurnAndFinishesTheOneItRuns(t *testing.T) {
	n, paused := pausableNode(t)
	n.h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60000})
	first := nspec("t1", 1, cliworker.Claude, "hi")
	if _, err := n.client.StartNodeTurn(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	paused.Store(true)
	second := inConversation(nspec("t2", 1, cliworker.Claude, "hi"), 8)
	if _, err := n.client.StartNodeTurn(t.Context(), second); !errors.Is(err, cliworker.ErrHeld) {
		t.Fatalf("a turn started on a paused computer: %v", err)
	}
	if attached, err := n.client.StartNodeTurn(t.Context(), first); err != nil || !attached {
		t.Fatalf("the turn that runs was lost: %v %v", attached, err)
	}
	if running := n.h.w.Activity(1); len(running) != 1 || running[0].Kind != nodeactivity.Turn || running[0].Name != "claude" || running[0].Since == 0 {
		t.Fatalf("%+v", running)
	}
	paused.Store(false)
	if _, err := n.client.StartNodeTurn(t.Context(), second); err != nil {
		t.Fatalf("after the resume: %v", err)
	}
}

func TestAPausedComputerStartsNoJobAndFinishesTheOneItRuns(t *testing.T) {
	n, paused := pausableNode(t)
	first := jobStart("sleep 60")
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), first); err != nil {
		t.Fatal(err)
	}
	statusIs(t, n, first.Job, nodejobs.Running)
	paused.Store(true)
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), jobStart("true")); !errors.Is(err, cliworker.ErrHeld) {
		t.Fatalf("a job started on a paused computer: %v", err)
	}
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), first); err != nil {
		t.Fatalf("the job that runs was lost: %v", err)
	}
	if kinds := n.kinds(); !slices.Equal(kinds, []nodeactivity.Kind{nodeactivity.Job}) {
		t.Fatalf("%v", kinds)
	}
	if _, err := n.client.NodeJobStop(context.Background(), nacct(1), first.Job); err != nil {
		t.Fatalf("a paused computer kept its job from being stopped: %v", err)
	}
	statusIs(t, n, first.Job, nodejobs.Stopped)
	if kinds := n.kinds(); len(kinds) != 0 {
		t.Fatalf("an ended job is still shown: %v", kinds)
	}
}

func TestAPausedComputerStartsNoSignIn(t *testing.T) {
	n, paused := pausableNode(t)
	paused.Store(true)
	if _, err := n.client.NodeStartLogin(t.Context(), nacct(1), cliworker.Claude, ""); !errors.Is(err, cliworker.ErrHeld) {
		t.Fatalf("a sign-in started on a paused computer: %v", err)
	}
	paused.Store(false)
	n.startLogin(t, cliworker.Claude, "")
	if kinds := n.kinds(); !slices.Equal(kinds, []nodeactivity.Kind{nodeactivity.SignIn}) {
		t.Fatalf("%v", kinds)
	}
}
