//go:build unix

package cliworker_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
)

var holds = map[nodeactivity.Hold]error{nodeactivity.Paused: cliworker.ErrHeld, nodeactivity.UnsafeAccount: cliworker.ErrUnsafeAccount}

func whileHeld(t *testing.T, test func(t *testing.T, n *nodeAPI, held *atomic.Bool, refusal error)) {
	t.Helper()
	for hold, refusal := range holds {
		t.Run(string(hold), func(t *testing.T) {
			n, held := holdableNode(t, hold)
			test(t, n, held, refusal)
		})
	}
}

func holdableNode(t *testing.T, hold nodeactivity.Hold) (*nodeAPI, *atomic.Bool) {
	t.Helper()
	return nodeHeldBy(t, hold.While)
}

func nodeHeldBy(t *testing.T, holding func(on func() bool) nodeactivity.Holding) (*nodeAPI, *atomic.Bool) {
	t.Helper()
	engine, held := inProcessEngine(t), &atomic.Bool{}
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Jobs, m.Refuse = engine, holding(held.Load)
	})
	return newNodeAPI(t, h), held
}

func (n *nodeAPI) kinds() []nodeactivity.Kind {
	var kinds []nodeactivity.Kind
	for _, item := range n.h.w.Activity(1) {
		kinds = append(kinds, item.Kind)
	}
	slices.Sort(kinds)
	return kinds
}

func TestAPausedComputerStartsNoTurnAndFinishesTheOneItRuns(t *testing.T) { whileHeld(t, startsNoTurn) }

func startsNoTurn(t *testing.T, n *nodeAPI, held *atomic.Bool, refusal error) {
	dirs := n.h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60000})
	first := nspec("t1", 1, cliworker.Claude, "hi")
	if _, err := n.client.StartNodeTurn(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the CLI to run", func() bool { return len(clitest.Calls(t, dirs.Config(cliworker.Claude))) == 1 })
	held.Store(true)
	second := inConversation(nspec("t2", 1, cliworker.Claude, "hi"), 8)
	if _, err := n.client.StartNodeTurn(t.Context(), second); !errors.Is(err, refusal) {
		t.Fatalf("a turn started on a paused computer: %v", err)
	}
	if attached, err := n.client.StartNodeTurn(t.Context(), first); err != nil || !attached {
		t.Fatalf("the turn that runs was lost: %v %v", attached, err)
	}
	if running := n.h.w.Activity(1); len(running) != 1 || running[0].Kind != nodeactivity.Turn || running[0].Name != "claude" || running[0].Since == 0 {
		t.Fatalf("%+v", running)
	}
	held.Store(false)
	if _, err := n.client.StartNodeTurn(t.Context(), second); err != nil {
		t.Fatalf("after the resume: %v", err)
	}
}

func TestAPausedComputerStartsNoJobAndFinishesTheOneItRuns(t *testing.T) { whileHeld(t, startsNoJob) }

func startsNoJob(t *testing.T, n *nodeAPI, held *atomic.Bool, refusal error) {
	first := jobStart("sleep 60")
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), first); err != nil {
		t.Fatal(err)
	}
	statusIs(t, n, first.Job, nodejobs.Running)
	held.Store(true)
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), jobStart("true")); !errors.Is(err, refusal) {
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

func TestAPausedComputerStartsNoSignIn(t *testing.T) { whileHeld(t, startsNoSignIn) }

func startsNoSignIn(t *testing.T, n *nodeAPI, held *atomic.Bool, refusal error) {
	held.Store(true)
	if _, err := n.client.NodeStartLogin(t.Context(), nacct(1), cliworker.Claude, ""); !errors.Is(err, refusal) {
		t.Fatalf("a sign-in started on a paused computer: %v", err)
	}
	held.Store(false)
	n.startLogin(t, cliworker.Claude, "")
	if kinds := n.kinds(); !slices.Equal(kinds, []nodeactivity.Kind{nodeactivity.SignIn}) {
		t.Fatalf("%v", kinds)
	}
}

func TestATurnThatWaitedForItsPlaceIsCheckedAgainBeforeItStarts(t *testing.T) {
	for name, tc := range map[string]struct {
		holding func(on func() bool) nodeactivity.Holding
		want    cliworker.Status
	}{
		"paused":                {nodeactivity.Paused.While, cliworker.StatusOK},
		"an unsafe account":     {nodeactivity.UnsafeAccount.While, cliworker.StatusFailed},
		"paused and unsafe too": {func(on func() bool) nodeactivity.Holding { return nodeactivity.NewHolding(on, on) }, cliworker.StatusFailed},
	} {
		t.Run(name, func(t *testing.T) {
			want := tc.want
			n, held := nodeHeldBy(t, tc.holding)
			dirs := n.h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60000})
			start := func(id string, conversation int64) {
				t.Helper()
				turn := inConversation(nspec(id, 1, cliworker.Claude, "hi"), conversation)
				turn.Session = fmt.Sprintf("00000000-0000-4000-8000-%012d", conversation)
				if _, err := n.client.StartNodeTurn(t.Context(), turn); err != nil {
					t.Fatal(err)
				}
			}
			const places = 3
			for i := range places {
				start(fmt.Sprintf("t%d", i), int64(i+1))
			}
			eventually(t, "every place to be taken", func() bool { return len(clitest.Calls(t, dirs.Config(cliworker.Claude))) == places })
			start("last", places+1)
			eventually(t, "the last turn to wait", func() bool { return n.h.w.Occupancy().Waiting == 1 })
			n.h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
			held.Store(true)
			n.h.w.Stop("t0")
			waited, _ := n.h.w.Turn("last")
			eventually(t, "the last turn to end", waited.Over)
			events, _, _ := waited.Events(0)
			if last := events[len(events)-1]; last.Status != want || want == cliworker.StatusFailed && last.Text != cliworker.ErrUnsafeAccount.Error() {
				t.Fatalf("%+v", last)
			}
		})
	}
}
