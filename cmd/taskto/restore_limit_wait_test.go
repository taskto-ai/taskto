package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/unattended"
)

type limitedAgent struct {
	db             *sql.DB
	starts, goesOn int
	outcome        conversations.Outcome
}

func (a *limitedAgent) Start(ctx context.Context, st conversations.Start) (conversations.Started, error) {
	a.starts++
	got := conversations.Started{Submission: int64(100 + a.starts)}
	err := a.db.QueryRowContext(ctx, `INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind, origin_routine_id, origin_submission)
		VALUES (?, ?, (SELECT coalesce(max(agent_id), 0) + 1 FROM conversations), ?, ?, 'routine', ?, ?) RETURNING id`,
		st.Workspace, st.User, st.Title, st.Origin.Key, st.Origin.RoutineID, got.Submission).Scan(&got.Conversation.ID)
	return got, err
}

func (a *limitedAgent) Outcome(context.Context, conversations.Ref, int64, time.Duration) (conversations.Outcome, error) {
	return a.outcome, nil
}

func (a *limitedAgent) Stop(context.Context, conversations.Ref) error { return nil }

func (a *limitedAgent) GoOn(context.Context, conversations.GoOn) error {
	a.goesOn++
	return conversations.ErrRuntimeDown
}

type limitedServer struct {
	t     *testing.T
	db    *sql.DB
	now   time.Time
	reset time.Time
	agent *limitedAgent
	svc   *routines.Service
	sch   *schedule.Service
}

func startLimitedServer(t *testing.T, d *sql.DB, now, reset time.Time) *limitedServer {
	t.Helper()
	s := &limitedServer{t: t, db: d, now: now, reset: reset, agent: &limitedAgent{db: d}}
	clock := func() time.Time { return s.now }
	s.svc = routines.New(d).WithClock(clock)
	s.sch = schedule.New(d, access.New(d, nil), schedule.Options{Clock: clock})
	s.svc.SetPolicy(agentpolicy.New(d))
	s.svc.SetLoginCheck(func(context.Context, *sql.Tx, int64, int64, string, string, string) (int64, bool, error) {
		return 7, true, nil
	})
	s.svc.SetLimits(func(context.Context, *sql.Tx, int64, string, string, time.Time) (bool, time.Time, error) {
		return s.reset.After(s.now), s.reset, nil
	})
	s.svc.SetConversations(s.agent)
	if err := s.svc.Enable(s.sch); err != nil {
		t.Fatal(err)
	}
	if err := s.svc.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *limitedServer) at(now time.Time) {
	s.now = now
	s.sch.RunDue(s.t.Context())
}

func (s *limitedServer) meetsItsLimit(conversation int64) {
	s.t.Helper()
	ctx := s.t.Context()
	turn := fmt.Sprintf("c%d-a", conversation)
	inTx := func(fn func(tx *sql.Tx) error) {
		s.t.Helper()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			s.t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := fn(tx); err != nil {
			s.t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			s.t.Fatal(err)
		}
	}
	inTx(func(tx *sql.Tx) error {
		work, _, err := s.svc.Turns().Find(ctx, tx, conversation, nil)
		if err != nil {
			return err
		}
		work.Kind, work.Conversation = s.svc.Turns().Name(), conversation
		_, _, err = unattended.Claim(ctx, tx, work, "identity", turn, "sent", s.now)
		return err
	})
	if ok, err := unattended.Offer(ctx, s.db, turn, 1); err != nil || !ok {
		s.t.Fatalf("offered = %v, %v", ok, err)
	}
	inTx(func(tx *sql.Tx) error {
		_, err := unattended.Start(ctx, tx, turn)
		return err
	})
	inTx(func(tx *sql.Tx) error {
		_, err := unattended.Finish(ctx, tx, s.svc.Turns(), turn, unattended.Outcome{Known: true, Launched: true, Status: "failed"}, s.now)
		return err
	})
	s.agent.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnLimit}
}

func TestARestoreEndsARunThatWaitsForItsLimitAndNothingStartsItAgain(t *testing.T) {
	ctx := t.Context()
	dir, member := removalsDataDir(t)
	live, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	now := time.Now().UTC().Add(-2 * time.Hour)
	reset := now.Add(5 * time.Hour)
	before := startLimitedServer(t, live, now, reset)
	r, err := before.svc.Create(ctx, 1, member, routines.Input{Title: "Report", Prompt: "p", Notify: routines.NotifyAgent,
		Calendar: schedule.Calendar{EveryMin: 60, Zone: "UTC"}, Model: routines.Model{Provider: "cli-codex", ModelID: "default", Account: "codex.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.ExecContext(ctx, `UPDATE routines SET accepted_at = created_at, accepted_by = owner_id, accepted_login = 7`); err != nil {
		t.Fatal(err)
	}
	if _, err := live.ExecContext(ctx, `INSERT INTO cli_switching (user_id, wait_for_limit) VALUES (?, 1)`, member); err != nil {
		t.Fatal(err)
	}
	resume := func(s *limitedServer) {
		t.Helper()
		no := false
		if _, err := s.svc.Update(ctx, 1, member, r.ID, routines.Patch{Paused: &no}); err != nil {
			t.Fatal(err)
		}
	}
	resume(before)
	before.at(now.Add(61 * time.Minute))
	run := count(t, live, `SELECT id FROM routine_runs WHERE state = 'running'`)
	before.meetsItsLimit(count(t, live, `SELECT conversation_id FROM routine_runs WHERE id = ?`, run))
	before.at(now.Add(62 * time.Minute))
	const waiting = `SELECT count(*) FROM routine_runs WHERE state = 'running' AND wait_reason = 'limit'`
	const openTurns = `SELECT count(*) FROM unattended_turns WHERE state <> 'ended'`
	if count(t, live, waiting) != 1 || count(t, live, openTurns+` AND waits = 1`) != 1 {
		t.Fatal("the run doesn't wait for its limit")
	}
	archive, env := archiveOfDir(t, dir)
	before.at(reset.Add(time.Minute))
	if before.agent.goesOn != 1 {
		t.Fatalf("without a restore the run went on %d times", before.agent.goesOn)
	}

	target := filepath.Join(t.TempDir(), "restored")
	var stderr bytes.Buffer
	if err := runRestore(ctx, []string{"-without-removals-log", "-data-dir", target, archive}, env, nil, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	d := restoredDB(t, target)
	ended := func(when string) {
		t.Helper()
		if n := count(t, d, `SELECT count(*) FROM routine_runs WHERE id = ? AND state = 'failed' AND error_code = 'routine_effects_unknown' AND wait_reason = '' AND wait_until IS NULL AND finished_at IS NOT NULL`, run); n != 1 {
			t.Fatalf("%s: the run has not ended", when)
		}
		if n := count(t, d, openTurns+` AND conversation_id = (SELECT conversation_id FROM routine_runs WHERE id = ?)`, run); n != 0 {
			t.Fatalf("%s: %d turns or waits of the run are open", when, n)
		}
	}
	ended("before the first start")
	if n := count(t, d, `SELECT count(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Fatalf("%d broken references", n)
	}
	after := startLimitedServer(t, d, reset.Add(2*time.Minute), reset)
	after.at(reset.Add(3 * time.Minute))
	after.at(reset.Add(2 * time.Hour))
	if after.agent.starts != 0 || after.agent.goesOn != 0 {
		t.Fatalf("after the restore %d started and %d went on", after.agent.starts, after.agent.goesOn)
	}
	ended("after the reset")
	resume(after)
	after.at(reset.Add(4 * time.Hour))
	if after.agent.starts != 1 || after.agent.goesOn != 0 || count(t, d, `SELECT count(*) FROM routine_runs`) != 2 {
		t.Fatalf("once turned on again %d started and %d went on", after.agent.starts, after.agent.goesOn)
	}
	ended("once turned on again")
}
