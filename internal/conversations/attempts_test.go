package conversations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/schedule"
)

type testClock struct{ offset atomic.Int64 }

func (c *testClock) now() time.Time { return time.Now().Add(time.Duration(c.offset.Load())) }

func (c *testClock) advance(d time.Duration) { c.offset.Add(int64(d)) }

type attemptEnv struct {
	*env
	owner *client
	ws    int64
	c     Conversation
	agent int64
	clock *testClock
	sch   *schedule.Service
}

func newAttemptEnv(t *testing.T) *attemptEnv {
	t.Helper()
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	a := &attemptEnv{env: e, owner: owner, ws: ws, c: c, agent: c.agentIDForTest(t, e), clock: &testClock{}}
	if _, err := e.db.Exec(`UPDATE conversations SET usage_mark = 1 WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	e.rt.rawEntries = map[int64][]json.RawMessage{a.agent: {json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"hi"}]}`)}}
	a.sch = schedule.New(e.db, access.New(e.db, nil), schedule.Options{Clock: a.clock.now})
	if err := e.svc.EnableSettling(a.sch); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE touches (conversation_id INTEGER NOT NULL)`,
		`CREATE TRIGGER count_touches AFTER UPDATE OF updated_at ON conversations BEGIN INSERT INTO touches VALUES (NEW.id); END`,
	} {
		if _, err := e.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func (a *attemptEnv) restart() (*Service, *schedule.Service) {
	a.t.Helper()
	svc := New(a.db, a.svc.agent)
	svc.admitLimit, svc.admitMargin = a.svc.admitLimit, a.svc.admitMargin
	sch := schedule.New(a.db, access.New(a.db, nil), schedule.Options{Clock: a.clock.now})
	if err := svc.EnableSettling(sch); err != nil {
		a.t.Fatal(err)
	}
	closeWithTest(a.t, svc)
	return svc, sch
}

func (a *attemptEnv) continueOnBackup() *httpResult {
	a.t.Helper()
	rec := a.owner.do(http.MethodPost, path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), a.continueBody("backup", "b-1", 1))
	return &httpResult{code: rec.Code, body: rec.Body.Bytes()}
}

type httpResult struct {
	code int
	body []byte
}

func (a *attemptEnv) replyLands() {
	a.rt.mu.Lock()
	defer a.rt.mu.Unlock()
	a.rt.rawEntries[a.agent] = append(a.rt.rawEntries[a.agent], usageEntries(2, 2)...)
}

func (a *attemptEnv) states() []string {
	a.t.Helper()
	rows, err := a.db.Query(`SELECT state FROM continue_attempts WHERE conversation_id = ? ORDER BY created_at, rowid`, a.c.ID)
	if err != nil {
		a.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			a.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (a *attemptEnv) mustBe(states ...string) {
	a.t.Helper()
	if got := a.states(); !slices.Equal(got, states) {
		a.t.Fatalf("the attempts are %v, want %v", got, states)
	}
}

func (a *attemptEnv) touches() int {
	a.t.Helper()
	return a.countRows(`SELECT COUNT(*) FROM touches WHERE conversation_id = ?`, a.c.ID)
}

func (a *attemptEnv) jobs() int {
	a.t.Helper()
	return a.countRows(`SELECT COUNT(*) FROM scheduled_jobs j JOIN continue_attempts c ON c.id = j.dedupe_key WHERE j.kind = ? AND c.ended_at IS NULL`, string(KindSettleContinue))
}

func (a *attemptEnv) recordedOnce() {
	a.t.Helper()
	if input, output, _ := agentUsage(a.t, a.env, a.owner.id); input != 3 || output != 2 {
		a.t.Fatalf("recorded usage = %d input, %d output, want the one reply once", input, output)
	}
	if n := a.touches(); n != 2 {
		a.t.Fatalf("the conversation was marked updated %d times, want 2: when the reply was admitted and when it ended", n)
	}
	if n := a.jobs(); n != 0 {
		a.t.Fatalf("%d settling jobs are left for a settled continue", n)
	}
}

func (a *attemptEnv) recordedNothing() {
	a.t.Helper()
	if input, output, turns := agentUsage(a.t, a.env, a.owner.id); input != 0 || output != 0 || turns != 0 {
		a.t.Fatalf("usage %d/%d/%d recorded for a reply that was never admitted", input, output, turns)
	}
	if n := a.touches(); n != 0 {
		a.t.Fatalf("the conversation was marked updated %d times for a reply that was never admitted", n)
	}
}

func TestAContinueWhoseAnswerWasLostIsAnsweredFromItsAttemptAndRecordedOnce(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.replyLands()
	rec := a.continueOnBackup()
	if rec.code != http.StatusAccepted {
		t.Fatalf("a continue the runtime admitted whose answer was lost answered %d %s, want 202", rec.code, rec.body)
	}
	waitFor(t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	a.recordedOnce()
	rt, err := a.svc.startRuntime(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	attempt, found, err := a.svc.loadAttempt(t.Context(), a.attemptID())
	if err != nil || !found {
		t.Fatalf("the attempt: %v, %v", found, err)
	}
	attempt.state = attemptAdmitted
	for range 2 {
		if err := a.svc.settle(t.Context(), rt, attempt); err != nil {
			t.Fatal(err)
		}
	}
	a.recordedOnce()
}

func (a *attemptEnv) attemptID() string {
	a.t.Helper()
	var id string
	if err := a.db.QueryRow(`SELECT id FROM continue_attempts WHERE conversation_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`, a.c.ID).Scan(&id); err != nil {
		a.t.Fatal(err)
	}
	return id
}

func TestAContinueAdmittedAfterTheWatchWouldHaveEndedIsSettledByTheJobAfterARestart(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.attemptErr = errors.New("the runtime is restarting")
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusServiceUnavailable {
		t.Fatalf("a continue whose outcome could not be read answered %d, want 503", rec.code)
	}
	a.mustBe(attemptPending)
	if a.jobs() != 1 {
		t.Fatalf("%d settling jobs for the pending attempt, want 1", a.jobs())
	}
	a.recordedNothing()
	a.owner.expect(http.StatusOK, http.MethodPatch, path(a.ws, fmt.Sprintf("/%d", a.c.ID)), map[string]any{"archived": true})
	if _, err := a.db.Exec(`DELETE FROM touches`); err != nil {
		t.Fatal(err)
	}
	a.rt.mu.Lock()
	a.rt.models[a.agent] = defaultModel
	a.rt.attemptErr = nil
	a.rt.mu.Unlock()

	_, sch := a.restart()
	a.clock.advance(time.Minute)
	sch.RunDue(t.Context())
	a.mustBe(attemptSettled)
	a.recordedOnce()
	sch.RunDue(t.Context())
	a.clock.advance(time.Hour)
	sch.RunDue(t.Context())
	a.recordedOnce()
}

func TestAContinueAnsweredWith500AfterItWasAdmittedIsAnsweredFromItsAttempt(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.lostWith = &agentrt.StatusError{Code: http.StatusInternalServerError, Message: "internal error"}
	a.replyLands()
	started := time.Now()
	rec := a.continueOnBackup()
	if rec.code != http.StatusAccepted {
		t.Fatalf("a continue answered 500 after it was admitted answered %d %s, want 202", rec.code, rec.body)
	}
	if took, least := time.Since(started), a.svc.admitLimit+a.svc.admitMargin; took < least {
		t.Fatalf("answered after %v, before the admit-by time and its margin (%v)", took, least)
	}
	waitFor(t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	a.recordedOnce()
}

func TestAModelChangedAfterTheCommitDoesNotHideAnAdmittedContinue(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.replyLands()
	a.rt.onAttempt = func() {
		a.rt.mu.Lock()
		defer a.rt.mu.Unlock()
		a.rt.models[a.agent] = defaultModel
		a.rt.revs[a.agent]++
	}
	rec := a.continueOnBackup()
	if rec.code != http.StatusAccepted {
		t.Fatalf("a continue admitted before the model was changed answered %d %s, want 202", rec.code, rec.body)
	}
	waitFor(t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	a.recordedOnce()
}

func TestARetryAfterARefusedAttemptIsNotTakenForTheFirst(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lateContinue, a.rt.enforceAdmitBy = true, true
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusServiceUnavailable {
		t.Fatalf("the continue the runtime held answered %d, want 503", rec.code)
	}
	a.mustHaveWaitedOutTheAdmission(time.Now())
	a.mustBe(attemptRefused)
	if rec := a.continueOnBackup(); rec.code != http.StatusAccepted {
		t.Fatalf("the retry answered %d %s, want 202", rec.code, rec.body)
	}
	var late *agentrt.StatusError
	if err := a.rt.landLate(); !errors.As(err, &late) || late.Reason != "too_late" {
		t.Fatalf("the first continue landing after its admit-by time = %v, want it refused as too_late and not as a stale revision", err)
	}
	waitFor(t, "the retry to settle", func() bool { return slices.Equal(a.states(), []string{attemptRefused, attemptSettled}) })
	a.recordedOnce()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE submission_id IS NOT NULL AND state = 'refused'`); n != 0 {
		t.Fatalf("a refused attempt holds a submission")
	}
}

func TestARetryThatTimesOutAfterAnAdmittedAttemptIsNotAnsweredWithItsSubmission(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.replyLands()
	first := a.continueOnBackup()
	if first.code != http.StatusAccepted {
		t.Fatalf("the first continue answered %d %s, want 202", first.code, first.body)
	}
	waitFor(t, "the first continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	firstID := a.attemptID()
	a.rt.mu.Lock()
	a.rt.stallContinue = true
	a.rt.mu.Unlock()
	retry := a.continueOnBackup()
	if retry.code != http.StatusServiceUnavailable {
		t.Fatalf("a retry the runtime never admitted answered %d %s, want 503", retry.code, retry.body)
	}
	a.mustBe(attemptSettled, attemptRefused)
	a.rt.mu.Lock()
	asked := slices.Clone(a.rt.attemptReqs)
	a.rt.mu.Unlock()
	if len(asked) != 1 || asked[0] == firstID {
		t.Fatalf("the retry asked the runtime about %v: its own attempt, not %s, is what says if it was admitted", asked, firstID)
	}
	a.recordedOnce()
}

func TestAContinueTheRuntimeRefusedIsRefusedAtOnceAndRecordsNothing(t *testing.T) {
	a := newAttemptEnv(t)
	a.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Message: "the conversation moved on", Reason: "moved"}
	a.replyLands()
	rec := a.continueOnBackup()
	if rec.code != http.StatusConflict || apiErrorCode(t, rec.body) != string(apierr.CodeConversationMoved) {
		t.Fatalf("a continue the runtime refused answered %d %s, want 409 conversation_moved", rec.code, rec.body)
	}
	a.mustBe(attemptRefused)
	a.recordedNothing()
	if n := a.jobs(); n != 0 {
		t.Fatalf("%d settling jobs for a refused continue", n)
	}
}

func TestAnUncertainContinueIsAnsweredAtOnceWhenTheServerShutsDownAndTheJobRefusesItLater(t *testing.T) {
	a := newAttemptEnv(t)
	const margin = 20 * time.Second
	a.rt.onReturn = func(time.Time) { a.svc.admitMargin = margin }
	a.rt.stallContinue = true
	a.rt.setOnContinue(a.svc.endStreams)
	a.replyLands()

	started := time.Now()
	rec := a.continueOnBackup()
	if rec.code != http.StatusServiceUnavailable {
		t.Fatalf("the stalled continue answered %d, want 503", rec.code)
	}
	if took := time.Since(started); took >= margin {
		t.Fatalf("the stalled continue was answered after %s: a server that is shutting down waits no longer than its runtime call", took)
	}
	a.mustBe(attemptPending)
	a.clock.advance(a.svc.admitLimit + margin/2)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptPending)
	if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ? AND last_run_at IS NOT NULL`, string(KindSettleContinue)); n != 1 {
		t.Fatalf("the settling job ran for %d attempts before the margin had passed, want 1", n)
	}
	a.clock.advance(margin + attemptEvery)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptRefused)
	a.recordedNothing()
}

func TestAContinuesSettlingJobIsDueOnlyAfterItsAdmitByTimeAndMargin(t *testing.T) {
	a := newAttemptEnv(t)
	a.svc.admitMargin = 5 * time.Second
	a.rt.setOnContinue(func() {
		if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs j JOIN continue_attempts c ON c.id = j.dedupe_key
			WHERE j.kind = ? AND CAST(round(unixepoch(j.run_at, 'subsec') * 1000) AS INTEGER) = c.admit_by + ?`, string(KindSettleContinue), a.svc.admitMargin.Milliseconds()); n != 1 {
			t.Errorf("%d settling jobs are due when the attempt's admit-by time and margin have passed, want 1", n)
		}
	})
	if rec := a.continueOnBackup(); rec.code != http.StatusAccepted {
		t.Fatalf("the continue answered %d %s, want 202", rec.code, rec.body)
	}
}

func TestAPendingAttemptWaitsWhileTheRuntimeCannotBeReadAndIsLostAfterItsBoundedAge(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.attemptErr = errors.New("the runtime is down")
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusServiceUnavailable {
		t.Fatalf("answered %d, want 503", rec.code)
	}
	a.clock.advance(time.Minute)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptPending)
	if a.jobs() != 1 {
		t.Fatal("the job gave up while the runtime could only be asked again later")
	}
	a.recordedNothing()
	a.clock.advance(attemptMaxAge)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptLost)
	a.recordedNothing()
	if a.jobs() != 0 {
		t.Fatal("a lost attempt keeps its job")
	}
}

func TestAnAdmittedAttemptWhoseReplyNeverEndsIsLostAfterItsBoundedAge(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.settle = make(chan struct{})
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusAccepted {
		t.Fatalf("answered %d, want 202", rec.code)
	}
	a.mustBe(attemptAdmitted)
	a.clock.advance(attemptMaxAge + time.Minute)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptLost)
	if a.jobs() != 0 {
		t.Fatal("a lost attempt keeps its job")
	}
}

func TestAnAttemptOfAnOwnerWhoseAccountIsDisabledWaitsUntilItIsEnabled(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.attemptErr = errors.New("the runtime is down")
	a.replyLands()
	a.continueOnBackup()
	a.rt.mu.Lock()
	a.rt.attemptErr = nil
	a.rt.mu.Unlock()
	if _, err := a.db.Exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, a.owner.id); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(time.Minute)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptPending)
	a.recordedNothing()
	if _, err := a.db.Exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, a.owner.id); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(2 * time.Minute)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptSettled)
	a.recordedOnce()
}

func TestAJobOfAnotherUserNeverSettlesAnAttemptOfThisOwner(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.attemptErr = errors.New("the runtime is down")
	a.replyLands()
	a.continueOnBackup()
	id := a.attemptID()
	other := a.invite(a.owner, a.ws, "other@example.com")
	if _, err := a.db.Exec(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindSettleContinue)); err != nil {
		t.Fatal(err)
	}
	a.rt.mu.Lock()
	a.rt.attemptErr = nil
	before := len(a.rt.attemptReqs)
	a.rt.mu.Unlock()
	job := schedule.Job{Kind: KindSettleContinue, UserID: other.id, WorkspaceID: a.ws, DedupeKey: id, RunAt: time.Now()}
	if _, err := a.sch.Schedule(t.Context(), a.db, job); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(time.Minute)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptPending)
	a.rt.mu.Lock()
	asked := len(a.rt.attemptReqs) - before
	a.rt.mu.Unlock()
	if asked != 0 || a.jobs() != 0 {
		t.Fatalf("another user's job asked the runtime %d times and left %d jobs", asked, a.jobs())
	}
	a.recordedNothing()
}

func TestAnEndedAttemptIsRemovedAfterItsRetentionAndWithItsConversation(t *testing.T) {
	a := newAttemptEnv(t)
	a.replyLands()
	a.continueOnBackup()
	waitFor(t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	a.clock.advance(attemptRetention + time.Minute)
	a.continueOnBackup()
	waitFor(t, "the second continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts`); n != 1 {
		t.Fatalf("%d attempts are kept, want only the one that ended inside the retention", n)
	}
	if _, err := a.db.Exec(`DELETE FROM conversations WHERE id = ?`, a.c.ID); err != nil {
		t.Fatal(err)
	}
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts`); n != 0 {
		t.Fatalf("%d attempts outlive their conversation", n)
	}
}

func TestTheRuntimeIsAskedForAnAttemptByItsIdAndIdsAreNotReused(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.replyLands()
	a.continueOnBackup()
	a.rt.lostAnswer = false
	a.rt.mu.Lock()
	ids := make([]string, 0, len(a.rt.attempts))
	for id := range a.rt.attempts {
		ids = append(ids, id)
	}
	a.rt.mu.Unlock()
	if len(ids) != 1 || len(ids[0]) != 32 || ids[0] != a.attemptID() {
		t.Fatalf("the runtime stored the attempt ids %v, want the one row's 32-character id", ids)
	}
	if first, second := newAttemptID(), newAttemptID(); first == second {
		t.Fatal("two attempts got the same id")
	}
}

func TestAGracefulShutdownDrainsAnUncertainContinueWithoutAnError(t *testing.T) {
	a := newAttemptEnv(t)
	a.svc.admitLimit, a.svc.admitMargin = 20*time.Second, 5*time.Second
	reached := make(chan struct{})
	a.rt.mu.Lock()
	a.rt.stallContinue = true
	a.rt.setOnContinue(func() { close(reached) })
	a.rt.mu.Unlock()
	tracker := drain.New()
	srv := &http.Server{Handler: tracker.Handler(a.h), ReadHeaderTimeout: 5 * time.Second}
	srv.RegisterOnShutdown(a.svc.EndStreams)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(ln) }()
	body, err := json.Marshal(a.continueBody("backup", "b-1", 1))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(a.owner.cookie)
	go func() {
		if res, err := http.DefaultClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
		}
	}()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the continue never reached the runtime")
	}
	if err := tracker.Shutdown(srv, 200*time.Millisecond, 2*time.Second); err != nil {
		t.Fatalf("the shutdown with an uncertain continue in flight ended with %v, want a clean drain", err)
	}
}
