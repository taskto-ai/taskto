package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodejobs"
)

func (w *jobWorld) pending(command string) int64 {
	w.t.Helper()
	now := w.s.now().UnixMilli()
	res, err := w.s.db.Exec(`INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, created_at, deadline_at)
		VALUES (?, 1, ?, 1, ?, 1, 1, ?, ?, ?)`, "j"+fmt.Sprintf("%032x", now+int64(len(command))), w.waitWorld.node.NodeID, w.conv, command, now, now+int64(2*time.Hour/time.Millisecond))
	if err != nil {
		w.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if err := w.s.write(context.Background(), func(tx *sql.Tx) error {
		return w.s.armJob(context.Background(), tx, jobRow{id: id, user: 1, workspace: 1, state: "starting"}, 0)
	}); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *jobWorld) runPaused(name string, during func()) {
	w.t.Helper()
	p := w.pauseAt(name)
	done := make(chan struct{})
	go func() {
		w.run()
		close(done)
	}()
	p.wait(w.t)
	during()
	w.resume(name, p)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		w.t.Fatal("the check never ended")
	}
}

func TestAStartThatWasDelayedNeverRunsAfterTheStopWasSaved(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	w.runPaused("job-start", func() {
		mustExec(t, w.s.db, `UPDATE node_jobs SET stop_asked=1 WHERE id=?`, id)
	})
	if w.node.started != 0 {
		t.Fatalf("the computer was asked to start %d jobs after the stop", w.node.started)
	}
	w.run()
	if state, _, _, _ := w.row(id); state != "stopped" && state != "starting" {
		t.Fatalf("the job is %q", state)
	}
}

func TestAStartThatWasDelayedNeverRunsOnceTheConversationLeftTheComputer(t *testing.T) {
	for name, change := range map[string]string{
		"the workspace is no longer served": `DELETE FROM node_workspaces WHERE node_id=1 AND workspace_id=1`,
		"the slot moved to another account": `INSERT INTO cli_sessions(conversation_id, account_id, session_id, used) VALUES (1, 2, 's2', 5)`,
		"the owner was disabled":            `UPDATE users SET disabled_at='2026-01-01T00:00:00.000Z' WHERE id=1`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newJobWorld(t)
			id := w.pending("make build")
			w.runPaused("job-start", func() {
				mustExec(t, w.s.db, strings.ReplaceAll(change, "node_id=1", fmt.Sprintf("node_id=%d", w.waitWorld.node.NodeID)))
			})
			if state, _, _, _ := w.row(id); state != "failed" || w.node.started != 0 {
				t.Fatalf("the job is %q and %d jobs were started", state, w.node.started)
			}
		})
	}
}

func TestARetriedStartChecksThePlacementAgain(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, w.waitWorld.node.NodeID)
	w.run()
	if state, _, _, _ := w.row(id); state != "failed" || w.node.started != 0 {
		t.Fatalf("the job is %q and %d jobs were started", state, w.node.started)
	}
}

func TestAStartWhoseLeaseWasLostSendsNothing(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	w.runPaused("job-start", func() {
		mustExec(t, w.s.db, `UPDATE scheduled_jobs SET lease = lease + 1 WHERE kind = ?`, string(KindJobCheck))
	})
	if state, _, _, _ := w.row(id); state != "starting" || w.node.started != 0 {
		t.Fatalf("the job is %q and %d jobs were started", state, w.node.started)
	}
}

func TestAStopForAJobTheComputerNeverSawStillEndsItThere(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	mustExec(t, w.s.db, `UPDATE node_jobs SET stop_asked=1 WHERE id=?`, id)
	w.run()
	if state, _, _, _ := w.row(id); state != "stopped" || len(w.node.stops) != 1 || w.node.started != 0 {
		t.Fatalf("the job is %q, stops %v, starts %d", state, w.node.stops, w.node.started)
	}
}

func TestALateStartThatTheComputerRefusesBecauseOfAStopEndsTheJob(t *testing.T) {
	w := newJobWorld(t)
	w.node.refuse = "job_stopped"
	job, err := w.s.StartJob(context.Background(), 1, JobRequest{Workspace: 1, Conversation: w.conv, Command: "ls"})
	if err != nil || job.State != "stopped" {
		t.Fatalf("%+v, %v", job, err)
	}
}

func TestAPersonWhoLeftTheWorkspaceStillGetsTheirJobStopped(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	mustExec(t, w.s.db, `DELETE FROM memberships WHERE user_id=1 AND workspace_id=1`)
	if n := w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=?`, string(KindJobCheck)); n != 1 {
		t.Fatalf("%d job checks are left after the person left", n)
	}
	w.advance(time.Minute)
	w.run()
	token := w.token_(job.ID)
	if len(w.node.stops) != 1 || w.node.stops[0] != token {
		t.Fatalf("the computer was asked to stop %v", w.node.stops)
	}
	if state, _, _, _ := w.row(job.ID); state != "stopped" {
		t.Fatalf("the job is %q", state)
	}
	if w.sender.delivered() != 0 {
		t.Fatal("the end of a job was sent to a person who left")
	}
}

func TestAJobsEndNeedsTheNamedAccountItRanOn(t *testing.T) {
	for name, tc := range map[string]struct {
		target    WakeTarget
		delivered bool
	}{
		"the account's own selection": {WakeTarget{Provider: "cli-claude", Account: "claude.1"}, true},
		"no account named":            {WakeTarget{Provider: "cli-claude"}, false},
		"a bare handle":               {WakeTarget{Provider: "cli-claude", Account: "claude"}, false},
		"another slot":                {WakeTarget{Provider: "cli-claude", Account: "claude-2.1"}, false},
		"another generation":          {WakeTarget{Provider: "cli-claude", Account: "claude.2"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newJobWorld(t)
			w.sender.target = &tc.target
			job := w.start("make build", true)
			w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "done")
			w.advance(time.Minute)
			w.run()
			_, wait, reason, _ := w.row(job.ID)
			if tc.delivered && (wait != "sent" || w.sender.delivered() != 1) {
				t.Fatalf("the wait is %q for %q, %d sent", wait, reason, w.sender.delivered())
			}
			if !tc.delivered && (wait != "refused" || reason != reasonPlacement || w.sender.delivered() != 0) {
				t.Fatalf("the wait is %q for %q, %d sent", wait, reason, w.sender.delivered())
			}
		})
	}
}

func TestAJobsOutputIsSentWithoutExpandingLinksInIt(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "see /w/1/conversations/9 and https://app.example/w/1/conversations/9\n")
	w.advance(time.Minute)
	w.run()
	id := fmt.Sprintf("node-job:%d", job.ID)
	if w.sender.times(id) != 1 || !w.sender.plain[id] {
		t.Fatalf("the end was sent %d times, without links: %v", w.sender.times(id), w.sender.plain[id])
	}
}

func TestATunnelThatDropsBeforeTheEndIsSentLeavesAnotherCheck(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "done")
	w.sender.before = func() { w.down() }
	w.advance(time.Minute)
	w.run()
	if w.sender.delivered() != 0 {
		t.Fatal("a message was sent through a tunnel that was gone")
	}
	if n := w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=? AND state='pending'`, string(KindJobCheck)); n != 1 {
		t.Fatalf("%d checks are waiting for the computer to return", n)
	}
	if _, wait, _, _ := w.row(job.ID); wait != "open" {
		t.Fatalf("the wait is %q", wait)
	}
	w.sender.before = nil
	w.up()
	eventually(t, "the end to be sent after the computer returned", func() bool {
		w.run()
		return w.sender.times(fmt.Sprintf("node-job:%d", job.ID)) == 1
	})
}

func TestAnOversizedReplyIsReadAgainWithoutItsTailOrIsAnError(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	w.node.mu.Lock()
	w.node.oversize = true
	w.node.mu.Unlock()
	got, err := w.s.ReadJob(context.Background(), 1, w.conv, job.ID)
	if err != nil || got.State != "running" {
		t.Fatalf("%+v, %v", got, err)
	}
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 2, "tail")
	w.advance(time.Minute)
	w.run()
	if state, _, _, exit := w.row(job.ID); state != "exited" || exit == nil || *exit != 2 {
		t.Fatalf("a job whose reply was too large is %q", state)
	}
}

func TestAnOversizedReplyThatStaysOversizedIsAnErrorAndNotNoNews(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	w.node.mu.Lock()
	w.node.oversizeAll = true
	w.node.mu.Unlock()
	if _, err := w.s.ReadJob(context.Background(), 1, w.conv, job.ID); err == nil {
		t.Fatal("a reply the server could not read was taken as no news")
	}
	if state, _, _, _ := w.row(job.ID); state != "running" {
		t.Fatalf("the job is %q", state)
	}
}

func TestTheJobListFitsTheToolLimitWithLongCommands(t *testing.T) {
	w := newJobWorld(t)
	now := w.s.now().UnixMilli()
	for i := range MaxListedJobs {
		mustExec(t, w.s.db, `INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, state, created_at, deadline_at, ended_at, tail)
			VALUES (?, 1, ?, 1, ?, 1, 1, ?, 'exited', ?, ?, ?, ?)`, fmt.Sprintf("j%032x", i), w.waitWorld.node.NodeID, w.conv, strings.Repeat("<", nodejobs.MaxCommand), now, now+1000, now+500, strings.Repeat("x", 16<<10))
	}
	list, err := w.s.Jobs(context.Background(), 1, w.conv)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if len(raw) > 64<<10 || len(list.Jobs) == 0 {
		t.Fatalf("%d jobs in %d bytes", len(list.Jobs), len(raw))
	}
	for _, job := range list.Jobs {
		if job.Tail != "" || len(job.Command) > jobListCommand+len("…") {
			t.Fatalf("a listed job carries a tail of %d bytes and a command of %d", len(job.Tail), len(job.Command))
		}
	}
	if _, err := w.s.ReadJob(context.Background(), 1, w.conv, list.Jobs[0].ID); errors.Is(err, ErrJobNotFound) {
		t.Fatal("a listed job can't be read")
	}
}

func TestAJobTokenMustBeAJAndThirtyTwoHexDigits(t *testing.T) {
	w := newJobWorld(t)
	insert := func(token string) error {
		_, err := w.s.db.Exec(`INSERT INTO node_jobs(token, user_id, node_id, workspace_id, conversation_id, account_id, generation, command, created_at, deadline_at)
			VALUES (?, 1, ?, 1, ?, 1, 1, 'x', 1, 2)`, token, w.waitWorld.node.NodeID, w.conv)
		return err
	}
	if err := insert("j" + strings.Repeat("ab", 16)); err != nil {
		t.Fatalf("a good token: %v", err)
	}
	for name, token := range map[string]string{
		"a non-hex character": "j" + strings.Repeat("a", 31) + "g",
		"one at the end":      "j" + strings.Repeat("a", 31) + "/",
		"an uppercase digit":  "j" + strings.Repeat("a", 31) + "A",
		"too short":           "j" + strings.Repeat("a", 31),
		"another first char":  "k" + strings.Repeat("a", 32),
		"a NUL and more":      "j" + strings.Repeat("a", 32) + "\x00" + strings.Repeat("g", 4),
		"a NUL inside":        "j" + strings.Repeat("a", 31) + "\x00" + "/",
	} {
		if err := insert(token); err == nil {
			t.Errorf("%s: %q was accepted", name, token)
		}
	}
}

func TestAStopTheComputerAnswersAsMissingIsNeverRecordedAsStopped(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	w.node.missing = true
	delete(w.node.jobs, w.token_(job.ID))
	mustExec(t, w.s.db, `UPDATE node_jobs SET stop_asked=1 WHERE id=?`, job.ID)
	w.advance(jobCheckWaiting + time.Minute)
	w.run()
	if len(w.node.stops) == 0 {
		t.Fatal("the stop was never sent")
	}
	if state, _, _, _ := w.row(job.ID); state != "running" {
		t.Fatalf("a stop the computer could not place left the job %q", state)
	}
	if n := w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=? AND state='pending'`, string(KindJobCheck)); n != 1 {
		t.Fatalf("%d checks keep the stop going", n)
	}
	w.node.missing = false
	w.advance(jobCheckWaiting + time.Minute)
	w.run()
	if state, _, _, _ := w.row(job.ID); state != "stopped" {
		t.Fatalf("the job is %q once the computer says it was never started", state)
	}
}

func TestAStartWhoseAnswerWasLostIsStoppedWhenItsPlacementNoLongerHolds(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	mustExec(t, w.s.db, `UPDATE node_jobs SET sent=1 WHERE id=?`, id)
	mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, w.waitWorld.node.NodeID)
	w.run()
	token := w.token_(id)
	if w.node.started != 0 || len(w.node.stops) != 1 || w.node.stops[0] != token {
		t.Fatalf("starts %d, stops %v", w.node.started, w.node.stops)
	}
	if state, _, _, _ := w.row(id); state != "stopped" {
		t.Fatalf("the job is %q", state)
	}
}

func TestTheStopOfAJobWhoseStartWasSentIsKeptUntilTheComputerConfirmsIt(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	mustExec(t, w.s.db, `UPDATE node_jobs SET sent=1 WHERE id=?`, id)
	mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, w.waitWorld.node.NodeID)
	w.node.refuse = "job_start"
	w.node.missing = true
	w.run()
	if state, _, _, _ := w.row(id); state == "failed" || state == "stopped" {
		t.Fatalf("the job is %q before the computer confirmed anything", state)
	}
	if n := w.count(`SELECT count(*) FROM node_jobs WHERE id=? AND stop_asked=1`, id); n != 1 {
		t.Fatal("the stop was not kept")
	}
	if n := w.count(`SELECT count(*) FROM scheduled_jobs WHERE kind=? AND state='pending'`, string(KindJobCheck)); n != 1 {
		t.Fatalf("%d checks keep the stop going", n)
	}
	w.node.missing = false
	w.advance(time.Minute)
	w.run()
	if state, _, _, _ := w.row(id); state != "stopped" {
		t.Fatalf("the job is %q", state)
	}
}

func TestAJobThatWasNeverSentFailsWhenItsPlacementNoLongerHolds(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, w.waitWorld.node.NodeID)
	w.run()
	if state, _, _, _ := w.row(id); state != "failed" || len(w.node.stops) != 0 {
		t.Fatalf("the job is %q, stops %v", state, w.node.stops)
	}
}

func TestAComputerThatLosesItsLastGrantIsToldToStopTheJobsBeforeItsTunnelIsClosed(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", false)
	mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, w.waitWorld.node.NodeID)
	w.s.Recheck(1)
	token := w.token_(job.ID)
	eventually(t, "the computer to be told to stop the job", func() bool {
		w.node.mu.Lock()
		defer w.node.mu.Unlock()
		return len(w.node.stops) == 1 && w.node.stops[0] == token
	})
	eventually(t, "the tunnel to be closed", func() bool { return !w.s.reg.Live(w.waitWorld.node.NodeID) })
}

func TestAComputerWithNoJobsIsDisconnectedAtOnce(t *testing.T) {
	w := newJobWorld(t)
	mustExec(t, w.s.db, `DELETE FROM node_workspaces WHERE node_id=?`, w.waitWorld.node.NodeID)
	w.s.Recheck(1)
	if w.s.reg.Live(w.waitWorld.node.NodeID) {
		t.Fatal("the tunnel of a computer with no grant and no job stayed open")
	}
}

func TestAJobsEndWhoseTurnFailedOnAnOfflineComputerIsSentAgainOnceItIsBack(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "done")
	w.advance(time.Minute)
	w.run()
	first := fmt.Sprintf("node-job:%d", job.ID)
	if w.sender.times(first) != 1 {
		t.Fatalf("the end was sent %d times", w.sender.times(first))
	}
	if _, wait, _, _ := w.row(job.ID); wait != "sent" {
		t.Fatalf("the wait is %q", wait)
	}
	w.s.JobTurnFailed(context.Background(), 1, w.conv+1)
	if _, wait, _, _ := w.row(job.ID); wait != "sent" {
		t.Fatalf("another conversation's failed turn reopened the wait: %q", wait)
	}
	w.s.JobTurnFailed(context.Background(), 1, w.conv)
	if _, wait, _, _ := w.row(job.ID); wait != "open" {
		t.Fatalf("the wait is %q after its turn failed", wait)
	}
	w.advance(jobCheckWaiting + time.Minute)
	w.run()
	second := first + ":1"
	if w.sender.times(second) != 1 || w.sender.times(first) != 1 {
		t.Fatalf("sent %d times first, %d times again", w.sender.times(first), w.sender.times(second))
	}
	if _, wait, _, _ := w.row(job.ID); wait != "sent" {
		t.Fatalf("the wait is %q after the second send", wait)
	}
}

func TestAJobsEndIsNotSentAgainForATurnThatFailedLongAfterItWasSent(t *testing.T) {
	w := newJobWorld(t)
	job := w.start("make build", true)
	w.node.finish(w.token_(job.ID), nodejobs.Exited, 0, "done")
	w.advance(time.Minute)
	w.run()
	w.advance(jobTurnWindow + time.Minute)
	w.s.JobTurnFailed(context.Background(), 1, w.conv)
	if _, wait, _, _ := w.row(job.ID); wait != "sent" {
		t.Fatalf("the wait is %q", wait)
	}
}

func TestAJobIsMarkedSentOnlyOnceItsStartIsAllowed(t *testing.T) {
	w := newJobWorld(t)
	id := w.pending("make build")
	if n := w.count(`SELECT count(*) FROM node_jobs WHERE id=? AND sent=0`, id); n != 1 {
		t.Fatal("a job nobody sent is marked sent")
	}
	w.run()
	if n := w.count(`SELECT count(*) FROM node_jobs WHERE id=? AND sent=1`, id); n != 1 {
		t.Fatal("a job whose start was allowed is not marked sent")
	}
}
