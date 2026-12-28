//go:build unix

package cliworker_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
)

func restrictedNode(t *testing.T) *nodeAPI {
	t.Helper()
	engine := inProcessEngine(t)
	return newNodeAPI(t, newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Jobs, m.AllowUnprompted = engine, true
		m.Refuse = nodeactivity.Holding{}.Restricting(func() bool { return true })
	}))
}

func TestARestrictedComputerRefusesToAllowEverythingWhateverTheServerSends(t *testing.T) {
	n := restrictedNode(t)
	touch := &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}
	dirs := n.h.dirs(t, 1, cliworker.Codex, clitest.Scenario{Tool: touch})
	turn := nspec("t1", 1, cliworker.Codex, "go")
	turn.Permissions = cliworker.AllowAll
	if _, err := n.client.StartNodeTurn(t.Context(), turn); !errors.Is(err, cliworker.ErrAsksAlways) {
		t.Fatalf("a turn that allows everything: %v", err)
	}
	if calls := clitest.Calls(t, dirs.Config(cliworker.Codex)); len(calls) != 0 || len(n.h.w.Activity(1)) != 0 {
		t.Fatalf("the CLI ran: %+v", calls)
	}
	if health, err := n.h.w.NodeHealth(); err != nil || health.AllowUnprompted {
		t.Fatalf("a restricted computer says it runs without asking: %+v %v", health, err)
	}
	asking := nspec("t2", 1, cliworker.Codex, "go")
	asking.Permissions = cliworker.Ask
	if _, err := n.client.StartNodeTurn(t.Context(), asking); err != nil {
		t.Fatal(err)
	}
	if q := nodeQuestion(t, n.h, 1); q.ID == "" {
		t.Fatal("a command ran without a question")
	}
}

func TestARestrictedComputerStartsAJobOnlyWithItsOwnersApproval(t *testing.T) {
	n := restrictedNode(t)
	job := jobStart("true")
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), job); !errors.Is(err, cliworker.ErrAsksAlways) {
		t.Fatalf("a job nobody approved, as an older server sends it: %v", err)
	}
	if _, err := n.client.NodeJob(t.Context(), nacct(1), job.Job, 0); !errors.Is(err, nodejobs.ErrNotFound) {
		t.Fatalf("the refused job is there: %v", err)
	}
	job.Approved = true
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), job); err != nil {
		t.Fatalf("an approved job: %v", err)
	}
	if info := waitJob(t, n, job.Job); info.Status != nodejobs.Exited {
		t.Fatalf("the approved job ended as %s", info.Status)
	}
}

func TestAnApprovalOfAJobTravelsInAHeaderThatAnOlderComputerIgnores(t *testing.T) {
	var headers []string
	var body string
	client := cliworker.NewRemoteWith(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		sent, _ := io.ReadAll(r.Body)
		headers, body = append(headers, r.Header.Get("X-Taskto-Approved")), body+string(sent)
		return nil, errors.New("not sent")
	})})
	for _, approved := range []bool{false, true} {
		job := jobStart("true")
		job.Approved = approved
		_, _ = client.NodeJobStart(t.Context(), nacct(1), job)
	}
	if strings.Join(headers, ",") != ",1" || strings.Contains(strings.ToLower(body), "approved") {
		t.Fatalf("headers %q, body %s", headers, body)
	}
}

func TestHaltedWorkEndsAndNewWorkStartsOnceItMayAgain(t *testing.T) {
	n, held := holdableNode(t, nodeactivity.UnsafeAccount)
	dirs := n.h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60000})
	if _, err := n.client.StartNodeTurn(t.Context(), nspec("t1", 1, cliworker.Claude, "hi")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the CLI to run", func() bool { return len(clitest.Calls(t, dirs.Config(cliworker.Claude))) == 1 })
	job := jobStart("sleep 60")
	if _, err := n.client.NodeJobStart(t.Context(), nacct(1), job); err != nil {
		t.Fatal(err)
	}
	statusIs(t, n, job.Job, nodejobs.Running)
	held.Store(true)
	n.h.w.HaltWork()
	if turn, ok := n.h.w.Turn("t1"); ok && !turn.Over() {
		t.Fatal("the turn goes on")
	}
	statusIs(t, n, job.Job, nodejobs.Stopped)
	held.Store(false)
	n.h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	if _, err := n.client.StartNodeTurn(t.Context(), nspec("t2", 1, cliworker.Claude, "hi")); err != nil {
		t.Fatalf("new work after the list was accepted: %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
