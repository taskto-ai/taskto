//go:build unix

package cliworker_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodejobs"
)

func jobID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "j" + hex.EncodeToString(b[:])
}

func inProcessEngine(t *testing.T) *nodejobs.Engine {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e, err := nodejobs.New(nodejobs.Config{
		Root: t.TempDir(), Exe: exe, Env: nodejobs.DefaultEnv(),
		Launch: func(_ string, args, _ []string) (*exec.Cmd, <-chan struct{}, error) {
			exited := make(chan struct{})
			go func() {
				nodejobs.Supervise(args[1], nil)
				close(exited)
			}()
			return nil, exited, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func newJobsNode(t *testing.T) (*nodeAPI, *nodejobs.Engine) {
	t.Helper()
	engine := inProcessEngine(t)
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Jobs = engine })
	return newNodeAPI(t, h), engine
}

func jobStart(command string) cliworker.NodeJobStart {
	return cliworker.NodeJobStart{User: 1, Job: jobID(), Conversation: 7, Command: command, Deadline: time.Now().Add(time.Hour).UnixMilli()}
}

func waitJob(t *testing.T, n *nodeAPI, id string) nodejobs.Info {
	t.Helper()
	var info nodejobs.Info
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		var err error
		if info, err = n.client.NodeJob(context.Background(), nacct(1), id, nodejobs.TailMax); err != nil {
			t.Fatal(err)
		}
		if info.Status.Over() {
			return info
		}
	}
	t.Fatalf("job %s did not end: %+v", id, info)
	return info
}

func TestAJobStartedThroughTheNodeRunsInTheConversationFolderAndReportsItsEnd(t *testing.T) {
	n, _ := newJobsNode(t)
	req := jobStart("pwd; echo hi; exit 4")
	info, err := n.client.NodeJobStart(context.Background(), nacct(1), req)
	if err != nil || info.ID != req.Job || info.Conversation != 7 {
		t.Fatalf("start: %+v, %v", info, err)
	}
	done := waitJob(t, n, req.Job)
	lines := strings.Split(done.Tail, "\n")
	if done.Exit == nil || *done.Exit != 4 || len(lines) < 2 || !strings.HasSuffix(lines[0], "/c7") || lines[1] != "hi" {
		t.Fatalf("done: %+v", done)
	}
	list, err := n.client.NodeJobs(context.Background(), nacct(1))
	if err != nil || len(list) != 1 || list[0].ID != req.Job || list[0].Tail != "" {
		t.Fatalf("list: %+v, %v", list, err)
	}
}

func TestAJobIsStoppedThroughTheNode(t *testing.T) {
	n, _ := newJobsNode(t)
	req := jobStart("sleep 60")
	if _, err := n.client.NodeJobStart(context.Background(), nacct(1), req); err != nil {
		t.Fatal(err)
	}
	info, err := n.client.NodeJobStop(context.Background(), nacct(1), req.Job)
	if err != nil || info.Status != nodejobs.Stopped {
		t.Fatalf("stop: %+v, %v", info, err)
	}
}

func TestAnotherPersonsJobAndAnotherAccountAreRefused(t *testing.T) {
	n, engine := newJobsNode(t)
	theirs := nodejobs.Request{ID: jobID(), User: 2, Conversation: 9, Command: "sleep 60", Dir: t.TempDir(), Deadline: time.Now().Add(time.Hour).UnixMilli()}
	if _, err := engine.Start(theirs); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = engine.Stop(theirs.ID) })
	ctx := context.Background()
	if _, err := n.client.NodeJob(ctx, nacct(1), theirs.ID, 0); !errors.Is(err, nodejobs.ErrNotFound) {
		t.Fatalf("reading another person's job: %v", err)
	}
	if _, err := n.client.NodeJobStop(ctx, nacct(1), theirs.ID); !errors.Is(err, nodejobs.ErrNotFound) {
		t.Fatalf("stopping another person's job: %v", err)
	}
	if list, err := n.client.NodeJobs(ctx, nacct(1)); err != nil || len(list) != 0 {
		t.Fatalf("listing: %+v, %v", list, err)
	}
	if info, _ := engine.Get(theirs.ID, 0); info.Status != nodejobs.Running {
		t.Fatalf("another person's job is %q", info.Status)
	}
	if _, err := n.client.NodeJobStart(ctx, nacct(2), cliworker.NodeJobStart{User: 2, Job: jobID(), Conversation: 7, Command: "true", Deadline: time.Now().Add(time.Hour).UnixMilli()}); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("starting as an account the computer is not paired to: %v", err)
	}
	if _, err := n.client.NodeJobs(ctx, nacct(2)); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("listing as an account the computer is not paired to: %v", err)
	}
}

func TestOnlyAFewJobsRunOnAComputer(t *testing.T) {
	n, _ := newJobsNode(t)
	ctx := context.Background()
	var ids []string
	for range nodejobs.MaxRunning {
		req := jobStart("sleep 60")
		if _, err := n.client.NodeJobStart(ctx, nacct(1), req); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, req.Job)
	}
	if _, err := n.client.NodeJobStart(ctx, nacct(1), jobStart("true")); !errors.Is(err, nodejobs.ErrLimit) {
		t.Fatalf("a fifth job: %v", err)
	}
	for _, id := range ids {
		_, _ = n.client.NodeJobStop(ctx, nacct(1), id)
	}
}

func TestAStartRepeatedAfterALostAnswerIsTheSameJob(t *testing.T) {
	n, _ := newJobsNode(t)
	req := jobStart("sleep 60")
	first, err := n.client.NodeJobStart(context.Background(), nacct(1), req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := n.client.NodeJobStart(context.Background(), nacct(1), req)
	if err != nil || again.Started != first.Started {
		t.Fatalf("again: %+v, %v", again, err)
	}
	other := req
	other.Command = "echo another"
	if _, err := n.client.NodeJobStart(context.Background(), nacct(1), other); !errors.Is(err, nodejobs.ErrExists) {
		t.Fatalf("another command under the same id: %v", err)
	}
	_, _ = n.client.NodeJobStop(context.Background(), nacct(1), req.Job)
}

func TestAComputerWithoutAJobEngineRefusesJobs(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	if _, err := n.client.NodeJobStart(context.Background(), nacct(1), jobStart("true")); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Fatalf("start: %v", err)
	}
	if _, err := n.client.NodeJobs(context.Background(), nacct(1)); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Fatalf("list: %v", err)
	}
}

func TestJobRoutesAreClosedAndMalformedRequestsAreRefused(t *testing.T) {
	n, _ := newJobsNode(t)
	id := jobID()
	for path, allow := range map[string]string{"/jobs": "GET, POST", "/jobs/" + id: "GET", "/jobs/" + id + "/stop": "POST"} {
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			rec := n.do(method, path, "", strings.NewReader(`{}`))
			if strings.Contains(allow, method) {
				if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
					t.Errorf("%s %s: %d", method, path, rec.Code)
				}
				continue
			}
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != allow {
				t.Errorf("%s %s: %d, Allow %q", method, path, rec.Code, rec.Header().Get("Allow"))
			}
		}
	}
	for _, path := range []string{"/jobs/", "/jobs/x", "/jobs/../turns", "/jobs/" + id + "/", "/jobs/" + id + "/stop/x", "/jobs/J" + id[1:]} {
		if rec := n.do("GET", path, "", nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", path, rec.Code)
		}
	}
	identity := cliworker.IdentityForTest(1)
	if rec := n.do("GET", "/jobs/"+id, "user=1&tail=-1", nil, identity); rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		t.Errorf("a negative tail: %d", rec.Code)
	}
	if rec := n.do("POST", "/jobs", "user=1", strings.NewReader(`{}`), identity); rec.Code != http.StatusBadRequest {
		t.Errorf("a start with a query: %d", rec.Code)
	}
	if rec := n.do("POST", "/jobs", "", strings.NewReader(`{"user":1,"job":"nope","conversation":7,"command":"true","deadline":1}`), identity); rec.Code != http.StatusBadRequest {
		t.Errorf("a start with a bad id: %d", rec.Code)
	}
	if rec := n.do("POST", "/jobs", "", strings.NewReader(`{"user":1,"job":"`+id+`","conversation":7,"command":"true","deadline":1,"extra":1}`), identity); rec.Code != http.StatusBadRequest {
		t.Errorf("a start with an unknown field: %d", rec.Code)
	}
}

func TestAnEscapedTailStillFitsTheReply(t *testing.T) {
	n, _ := newJobsNode(t)
	req := jobStart("i=0; while [ $i -lt 600 ]; do printf '<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<<'; i=$((i+1)); done; echo done")
	if _, err := n.client.NodeJobStart(context.Background(), nacct(1), req); err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, n, req.Job)
	if done.Status != nodejobs.Exited || !strings.HasSuffix(done.Tail, "<<done\n") || len(done.Tail) < 4000 {
		t.Fatalf("done: status %q, tail of %d bytes", done.Status, len(done.Tail))
	}
	rec := n.do("GET", "/jobs/"+req.Job, "user=1&tail=8192", nil, cliworker.IdentityForTest(1))
	if rec.Code != http.StatusOK || rec.Body.Len() > cliworker.NodeMaxJobReply {
		t.Fatalf("a reply of %d bytes, status %d", rec.Body.Len(), rec.Code)
	}
}

func TestAStopThatArrivesBeforeItsStartKeepsTheJobFromStarting(t *testing.T) {
	n, engine := newJobsNode(t)
	ctx := context.Background()
	req := jobStart("echo ran")
	if _, err := n.client.NodeJobStop(ctx, nacct(1), req.Job); !errors.Is(err, nodejobs.ErrNotFound) {
		t.Fatalf("stopping a job that is not there: %v", err)
	}
	if _, err := n.client.NodeJobStart(ctx, nacct(1), req); !errors.Is(err, nodejobs.ErrStopped) {
		t.Fatalf("the start that came late: %v", err)
	}
	if _, err := engine.Get(req.Job, 0); !errors.Is(err, nodejobs.ErrNotFound) {
		t.Fatalf("the job exists: %v", err)
	}
	theirs := nodejobs.Request{ID: jobID(), User: 2, Conversation: 9, Command: "sleep 60", Dir: t.TempDir(), Deadline: time.Now().Add(time.Hour).UnixMilli()}
	if _, err := engine.Start(theirs); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = engine.Stop(theirs.ID) })
	if _, err := n.client.NodeJobStop(ctx, nacct(1), theirs.ID); !errors.Is(err, nodejobs.ErrNotFound) {
		t.Fatalf("stopping another person's job: %v", err)
	}
	if info, _ := engine.Get(theirs.ID, 0); info.Status != nodejobs.Running {
		t.Fatalf("another person's job is %q", info.Status)
	}
}
