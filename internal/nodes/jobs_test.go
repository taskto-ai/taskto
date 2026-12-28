package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodejobs"
)

type fakeJobs struct {
	mu          sync.Mutex
	jobs        map[string]*nodejobs.Info
	starts      map[string]cliworker.NodeJobStart
	approved    []bool
	stops       []string
	refuse      string
	started     int
	oversize    bool
	oversizeAll bool
	missing     bool
}

func (f *fakeJobs) finish(id string, status nodejobs.Status, exit int, tail string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[id]
	j.Status, j.Ended, j.Tail = status, time.Now().UnixMilli(), tail
	if status == nodejobs.Exited {
		j.Exit = &exit
	}
}

func (f *fakeJobs) tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for id := range f.starts {
		out = append(out, id)
	}
	return out
}

func (f *fakeJobs) reply(w http.ResponseWriter, info nodejobs.Info) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(info)
}

func (f *fakeJobs) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", graceHealthy(1800))
	mux.HandleFunc("POST /jobs", func(w http.ResponseWriter, r *http.Request) {
		var req cliworker.NodeJobStart
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Check() != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.refuse != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprintf(w, `{"error":"x","code":%q}`, f.refuse)
			return
		}
		f.started++
		f.approved = append(f.approved, r.Header.Get("X-Taskto-Approved") == "1")
		if f.jobs == nil {
			f.jobs, f.starts = map[string]*nodejobs.Info{}, map[string]cliworker.NodeJobStart{}
		}
		if _, ok := f.jobs[req.Job]; !ok {
			f.jobs[req.Job] = &nodejobs.Info{ID: req.Job, Conversation: req.Conversation, Status: nodejobs.Running, Started: time.Now().UnixMilli()}
			f.starts[req.Job] = req
		}
		f.reply(w, *f.jobs[req.Job])
	})
	mux.HandleFunc("GET /jobs/{job}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		j, ok := f.jobs[r.PathValue("job")]
		if ok && (f.oversizeAll || f.oversize && r.URL.Query().Get("tail") != "0") {
			big := *j
			big.Tail = strings.Repeat("a", 40<<10)
			f.reply(w, big)
			return
		}
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"error":"x","code":"job_missing"}`)
			return
		}
		f.reply(w, *j)
	})
	mux.HandleFunc("POST /jobs/{job}/stop", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		j, ok := f.jobs[r.PathValue("job")]
		if !ok {
			f.stops = append(f.stops, r.PathValue("job"))
			code, status := "job_stopped", http.StatusConflict
			if f.missing {
				code, status = "job_missing", http.StatusNotFound
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"error":"x","code":%q}`, code)
			return
		}
		f.stops = append(f.stops, j.ID)
		if j.Status == nodejobs.Running {
			j.Status, j.Ended = nodejobs.Stopped, time.Now().UnixMilli()
		}
		f.reply(w, *j)
	})
	return mux
}

type jobWorld struct {
	*waitWorld
	node *fakeJobs
	live *liveNode
}

func newJobWorld(t *testing.T) *jobWorld {
	t.Helper()
	w := &jobWorld{waitWorld: newWaitWorld(t), node: &fakeJobs{}}
	w.up()
	return w
}

func (w *jobWorld) up() {
	w.t.Helper()
	w.live = w.upHealthy(1, w.waitWorld.node.NodeID, w.waitWorld.node.Credential, w.node.handler())
}

func (w *jobWorld) down() {
	w.t.Helper()
	_ = w.live.ws.Close()
	eventually(w.t, "the computer to be gone", func() bool { return !w.s.reg.Live(w.waitWorld.node.NodeID) })
}

func (w *jobWorld) start(command string, wait bool) NodeJob {
	w.t.Helper()
	job, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: command, Hours: 2, Wait: wait})
	if err != nil {
		w.t.Fatalf("starting %q: %v", command, err)
	}
	return job
}

func (w *jobWorld) row(id int64) (state, wait, reason string, exit *int64) {
	w.t.Helper()
	var code *int64
	if err := w.s.db.QueryRow(`SELECT state, wait, wait_reason, exit_code FROM node_jobs WHERE id=?`, id).Scan(&state, &wait, &reason, &code); err != nil {
		w.t.Fatal(err)
	}
	return state, wait, reason, code
}

func (w *jobWorld) token_(id int64) string {
	w.t.Helper()
	var token string
	if err := w.s.db.QueryRow(`SELECT token FROM node_jobs WHERE id=?`, id).Scan(&token); err != nil {
		w.t.Fatal(err)
	}
	return token
}

func TestAJobStartsOnTheComputerWithItsOwnDeadline(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	if job.State != "running" || job.Command != "make build" || job.Conversation != w.conv {
		t.Fatalf("job = %+v", job)
	}
	token := w.token_(job.ID)
	got, ok := w.node.starts[token]
	if !ok || got.Command != "make build" || got.User != 1 || got.Conversation != w.conv {
		t.Fatalf("the computer was asked %+v", got)
	}
	created, _ := time.Parse(time.RFC3339, job.CreatedAt)
	deadline, _ := time.Parse(time.RFC3339, job.DeadlineAt)
	if deadline.Sub(created) != 2*time.Hour || got.Deadline != deadline.UnixMilli() {
		t.Fatalf("the deadline is %v after the start, the computer was told %d", deadline.Sub(created), got.Deadline)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action='node_job_started'`); n != 1 {
		t.Fatalf("%d audit events for the start", n)
	}
}

func TestAJobStartIsRefusedWhenItsRequestIsNotValid(t *testing.T) {
	w := newJobWorld(t)
	for name, req := range map[string]JobRequest{
		"no command":   {Workspace: 1, Conversation: w.conv, Command: "  "},
		"too long":     {Workspace: 1, Conversation: w.conv, Command: strings.Repeat("x", nodejobs.MaxCommand+1)},
		"a NUL":        {Workspace: 1, Conversation: w.conv, Command: "a\x00b"},
		"73 hours":     {Workspace: 1, Conversation: w.conv, Command: "ls", Hours: 73},
		"negative":     {Workspace: 1, Conversation: w.conv, Command: "ls", Hours: -1},
		"bad encoding": {Workspace: 1, Conversation: w.conv, Command: "\xff"},
	} {
		if _, err := w.s.StartJob(context.Background(), 1, req); !errors.Is(err, ErrJobInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if w.node.started != 0 {
		t.Fatal("an invalid job reached the computer")
	}
}

func TestOneApprovalStartsAtMostOneJob(t *testing.T) {
	w := newJobWorld(t)
	req := JobRequest{Workspace: 1, Conversation: w.conv, Command: "make build", Approval: "allow-1"}
	first, err := w.s.StartJob(context.Background(), 1, req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := w.s.StartJob(context.Background(), 1, req)
	if err != nil || again.ID != first.ID {
		t.Fatalf("a retried start made %+v, %v", again, err)
	}
	req.Command = "rm -rf build"
	if _, err := w.s.StartJob(context.Background(), 1, req); !errors.Is(err, ErrJobInvalid) {
		t.Fatalf("another command under the same approval: %v", err)
	}
	if n := w.count(`SELECT count(*) FROM node_jobs`); n != 1 || w.node.started != 1 {
		t.Fatalf("%d rows, %d starts", n, w.node.started)
	}
}

func TestAJobKeepsRunningWhenTheTunnelDropsAndItsEndContinuesTheConversationOnce(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	token := w.token_(job.ID)
	w.down()
	w.advance(2 * time.Minute)
	w.run()
	if state, wait, _, _ := w.row(job.ID); state != "running" || wait != "open" {
		t.Fatalf("a dropped tunnel left the job %q with its wait %q", state, wait)
	}
	w.node.finish(token, nodejobs.Exited, 3, "tests failed\n")
	w.up()
	eventually(t, "the job to be checked and its end sent", func() bool {
		w.run()
		return w.sender.times(fmt.Sprintf("node-job:%d", job.ID)) == 1
	})
	w.run()
	w.run()
	if n := w.sender.times(fmt.Sprintf("node-job:%d", job.ID)); n != 1 || w.sender.delivered() != 1 {
		t.Fatalf("the end was sent %d times: %v", n, w.sender.sent)
	}
	message := w.sender.contents[fmt.Sprintf("node-job:%d", job.ID)]
	if !strings.Contains(message, "exited with code 3") || !strings.Contains(message, "tests failed") || !strings.Contains(message, "make build") {
		t.Fatalf("the message is %q", message)
	}
	if state, wait, _, exit := w.row(job.ID); state != "exited" || wait != "sent" || exit == nil || *exit != 3 {
		t.Fatalf("the job is %q with its wait %q and exit %v", state, wait, exit)
	}
}

func TestAJobWithNoWaitSendsNothingWhenItEnds(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "ok")
	w.advance(time.Minute)
	w.run()
	if state, _, _, _ := w.row(job.ID); state != "exited" || w.sender.delivered() != 0 {
		t.Fatalf("the job is %q and %d messages were sent", state, w.sender.delivered())
	}
}

func TestAWaitCanBeAskedLaterAndCanceled(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	got, err := w.s.WaitForJob(context.Background(), 1, w.conv, job.ID)
	if err != nil || !got.Waiting {
		t.Fatalf("%+v, %v", got, err)
	}
	if err := w.s.CancelJobWait(context.Background(), 1, job.ID); err != nil {
		t.Fatal(err)
	}
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "ok")
	w.advance(time.Minute)
	w.run()
	if w.sender.delivered() != 0 {
		t.Fatal("a canceled wait was sent")
	}
	if err := w.s.CancelJobWait(context.Background(), 1, job.ID); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("canceling twice: %v", err)
	}
	if _, err := w.s.WaitForJob(context.Background(), 1, w.conv, job.ID); !errors.Is(err, ErrJobInvalid) {
		t.Fatalf("waiting for a job that ended: %v", err)
	}
}

func TestStoppingAJobAsksTheComputerToEndItsWholeTree(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	stopped, err := w.s.StopJob(context.Background(), 1, w.conv, job.ID)
	if err != nil || stopped.State != "stopped" {
		t.Fatalf("%+v, %v", stopped, err)
	}
	if len(w.node.stops) != 1 || w.node.stops[0] != w.token_(job.ID) {
		t.Fatalf("the computer was asked to stop %v", w.node.stops)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action='node_job_stopped'`); n != 1 {
		t.Fatalf("%d audit events for the stop", n)
	}
	if _, err := w.s.StopJob(context.Background(), 1, w.conv, job.ID); err != nil || w.count(`SELECT count(*) FROM audit_events WHERE action='node_job_stopped'`) != 1 {
		t.Fatalf("stopping again: %v", err)
	}
	w.advance(time.Minute)
	w.run()
	if w.sender.times(fmt.Sprintf("node-job:%d", job.ID)) != 1 || !strings.Contains(w.sender.contents[fmt.Sprintf("node-job:%d", job.ID)], "was stopped") {
		t.Fatalf("the stop did not continue the conversation: %v", w.sender.contents)
	}
}

func TestAStopAskedWhileTheComputerIsOfflineIsSentWhenItReturns(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	w.down()
	got, err := w.s.StopJob(context.Background(), 1, w.conv, job.ID)
	if err != nil || got.State != "running" || !got.Stopping {
		t.Fatalf("%+v, %v", got, err)
	}
	w.up()
	eventually(t, "the stop to reach the computer", func() bool {
		w.run()
		state, _, _, _ := w.row(job.ID)
		return state == "stopped"
	})
}

func TestAnotherPersonNeverSeesStopsOrWaitsForAJob(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	ctx := context.Background()
	if _, err := w.s.ReadJob(ctx, 2, 0, job.ID); !errors.Is(err, ErrJobNotFound) {
		t.Errorf("read: %v", err)
	}
	if _, err := w.s.StopJob(ctx, 2, 0, job.ID); !errors.Is(err, ErrJobNotFound) {
		t.Errorf("stop: %v", err)
	}
	if _, err := w.s.WaitForJob(ctx, 2, w.conv, job.ID); !errors.Is(err, ErrJobNotFound) {
		t.Errorf("wait: %v", err)
	}
	if err := w.s.CancelJobWait(ctx, 2, job.ID); !errors.Is(err, ErrJobNotFound) {
		t.Errorf("cancel: %v", err)
	}
	if list, err := w.s.Jobs(ctx, 2, 0); err != nil || len(list.Jobs) != 0 {
		t.Errorf("list: %+v, %v", list, err)
	}
	if _, err := w.s.StartJob(ctx, 2, JobRequest{Workspace: 1, Conversation: w.conv, Command: "ls"}); !errors.Is(err, ErrJobUnavailable) {
		t.Errorf("a start in another person's conversation: %v", err)
	}
	if _, err := w.s.ReadJob(ctx, 1, w.conv+1, job.ID); !errors.Is(err, ErrJobNotFound) {
		t.Errorf("a read from another conversation: %v", err)
	}
	if len(w.node.stops) != 0 || w.node.started != 1 {
		t.Fatalf("the computer saw stops %v and %d starts", w.node.stops, w.node.started)
	}
	for _, c := range []struct{ method, path string }{{"POST", "/api/me/jobs/%d/stop"}, {"DELETE", "/api/me/jobs/%d/wait"}} {
		body := ""
		if c.method == "POST" {
			body = "{}"
		}
		if rec := w.request(c.method, fmt.Sprintf(c.path, job.ID), body, 2, "192.0.2.2:1"); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "node_job_not_found") {
			t.Errorf("%s as another person: %d %s", c.method, rec.Code, rec.Body.String())
		}
	}
	if rec := w.request("GET", "/api/me/jobs", "", 2, "192.0.2.2:1"); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "make build") {
		t.Errorf("list as another person: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTheOwnerListsAndStopsAJobThroughTheRoutes(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	rec := w.request("GET", fmt.Sprintf("/api/me/jobs?conversation=%d", w.conv), "", 1, "192.0.2.1:1")
	var list NodeJobList
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Jobs) != 1 || list.Jobs[0].ID != job.ID || !list.Jobs[0].Waiting {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.request("GET", "/api/me/jobs?conversation=abc", "", 1, "192.0.2.1:1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("a bad conversation: %d", rec.Code)
	}
	if rec := w.request("DELETE", fmt.Sprintf("/api/me/jobs/%d/wait", job.ID), "", 1, "192.0.2.1:1"); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	rec = w.request("POST", fmt.Sprintf("/api/me/jobs/%d/stop", job.ID), "{}", 1, "192.0.2.1:1")
	var stopped NodeJob
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &stopped) != nil || stopped.State != "stopped" {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAComputerRunsAtMostFourJobsAndAPersonEight(t *testing.T) {
	w := newJobWorld(t)
	for range nodejobs.MaxRunning {
		w.start("sleep 1000", false)
	}
	if _, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "sleep 1000"}); !errors.Is(err, ErrJobLimit) {
		t.Fatalf("the fifth job: %v", err)
	}
	for _, token := range w.node.tokens()[:1] {
		w.node.finish(token, nodejobs.Exited, 0, "")
	}
	w.advance(time.Minute)
	w.run()
	w.start("sleep 1000", false)
	mustExec(t, w.s.db, `UPDATE node_jobs SET state='exited', ended_at=1, exit_code=0 WHERE state='running' AND id>1`)
	second, third := w.granted(1), w.granted(1)
	if _, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "sleep 1000"}); err != nil {
		t.Fatalf("a job under both limits: %v", err)
	}
	seed := func(node int64, n int) {
		for range n {
			mustExec(t, w.s.db, `INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, created_at, deadline_at)
				VALUES (?, 1, ?, 1, ?, 1, 1, 'x', 1, 2)`, fmt.Sprintf("j%032x", time.Now().UnixNano()), node, w.conv)
			time.Sleep(time.Microsecond)
		}
	}
	unfinished := w.count(`SELECT count(*) FROM node_jobs WHERE state IN ('starting', 'running')`)
	seed(second.NodeID, 4)
	seed(third.NodeID, MaxUnfinishedJobs-4-unfinished)
	if _, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "sleep 1000"}); !errors.Is(err, ErrJobLimit) {
		t.Fatalf("the ninth unfinished job of a person: %v", err)
	}
}

func TestAJobTheComputerRefusesFailsAndOneItNoLongerKnowsIsLost(t *testing.T) {
	w := newJobWorld(t)
	for _, code := range []string{"job_limit", "paused"} {
		w.node.refuse = code
		if job, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "ls", Wait: true}); err != nil || job.State != "failed" {
			t.Fatalf("%s: %+v, %v", code, job, err)
		}
	}
	w.node.refuse = ""
	job := w.start("make build", false)
	w.node.mu.Lock()
	delete(w.node.jobs, w.token_(job.ID))
	w.node.mu.Unlock()
	w.advance(time.Minute)
	w.run()
	if state, _, _, _ := w.row(job.ID); state != "lost" {
		t.Fatalf("a job the computer forgot is %q", state)
	}
}

func TestAJobItsComputerNeverReportsAgainIsLostAfterItsDeadline(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	w.down()
	w.advance(time.Hour)
	w.run()
	if state, _, _, _ := w.row(job.ID); state != "running" {
		t.Fatalf("an hour offline made the job %q", state)
	}
	w.advance(time.Hour + jobLostGrace + time.Minute)
	w.run()
	if state, wait, _, _ := w.row(job.ID); state != "lost" || wait != "open" {
		t.Fatalf("the job is %q with its wait %q", state, wait)
	}
	w.advance(jobWaitKeep + jobCheckWaiting)
	w.run()
	if _, wait, reason, _ := w.row(job.ID); wait != "refused" || reason != "expired" || w.sender.delivered() != 0 {
		t.Fatalf("the wait is %q for %q, %d sent", wait, reason, w.sender.delivered())
	}
}

func TestAJobsEndIsNeverSentToAConversationThatMovedOrLeft(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(w *jobWorld)
		reason string
	}{
		{"the conversation's slot moved to another account", func(w *jobWorld) {
			mustExec(t, w.s.db, `INSERT INTO cli_sessions(conversation_id, account_id, session_id, used) VALUES (1, 2, 's2', 5)`)
		}, reasonPlacement},
		{"the workspace is no longer served by the computer", func(w *jobWorld) {
			mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, w.waitWorld.node.NodeID)
		}, reasonAccount},
		{"the owner is disabled", func(w *jobWorld) {
			mustExec(t, w.s.db, `UPDATE users SET disabled_at='2026-01-01T00:00:00.000Z' WHERE id=1`)
		}, reasonAccount},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newJobWorld(t)
			job := w.start("make build", true)
			w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "done")
			tc.change(w)
			w.advance(time.Minute)
			w.run()
			if _, wait, reason, _ := w.row(job.ID); wait != "refused" || reason != tc.reason || w.sender.delivered() != 0 {
				t.Fatalf("the wait is %q for %q, %d sent", wait, reason, w.sender.delivered())
			}
		})
	}
}

func TestRemovingAComputerLosesItsJobsAndCancelsTheirWaits(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	mustExec(t, w.s.db, `UPDATE nodes SET removed_at=? WHERE id=?`, time.Now().UnixMilli(), w.waitWorld.node.NodeID)
	if state, wait, reason, _ := w.row(job.ID); state != "lost" || wait != "canceled" || reason != "removed" {
		t.Fatalf("a removed computer: job %q, wait %q for %q", state, wait, reason)
	}
}

func TestLeavingAWorkspaceCancelsTheWaitsOfItsJobsAndAsksThemToStop(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	mustExec(t, w.s.db, `DELETE FROM memberships WHERE user_id=1 AND workspace_id=1`)
	if state, wait, reason, _ := w.row(job.ID); state != "running" || wait != "canceled" || reason != "left" || w.count(`SELECT stop_asked FROM node_jobs WHERE id=?`, job.ID) != 1 {
		t.Fatalf("a person who left: job %q, wait %q for %q", state, wait, reason)
	}
}

func TestAJobStartNeedsALiveComputerWhereTheConversationRuns(t *testing.T) {
	w := newJobWorld(t)
	w.down()
	if _, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "ls"}); !errors.Is(err, ErrJobUnavailable) {
		t.Fatalf("an offline computer: %v", err)
	}
	if n := w.count(`SELECT count(*) FROM node_jobs`); n != 0 {
		t.Fatalf("%d rows", n)
	}
}

func TestAJobsEndIsNotSentWhenTheConversationWouldRunOnAnotherCLI(t *testing.T) {
	w := newJobWorld(t)
	w.sender.target = &WakeTarget{Provider: "cli-codex"}
	job := w.start("make build", true)
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "done")
	w.advance(time.Minute)
	w.run()
	if _, wait, reason, _ := w.row(job.ID); wait != "refused" || reason != reasonPlacement || w.sender.delivered() != 0 {
		t.Fatalf("the wait is %q for %q, %d sent", wait, reason, w.sender.delivered())
	}
}

func TestAComputerIsToldWhichJobsTheirOwnerApproved(t *testing.T) {
	w := newJobWorld(t)
	for _, approval := range []string{"", "allow-1"} {
		if _, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "make build", Approval: approval}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(w.node.approved, []bool{false, true}) {
		t.Fatalf("approved %v", w.node.approved)
	}
}

func TestAJobThatAComputerNeedsApprovedFails(t *testing.T) {
	w := newJobWorld(t)
	w.node.refuse = "asks_always"
	job, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "make build"})
	if err != nil || job.State != "failed" {
		t.Fatalf("%+v %v", job, err)
	}
}
