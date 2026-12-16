package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/schedule"
)

const sidecarEntry = "../../agent/dist/test-entry.js"

type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) has(fragment string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Contains(o.buf.String(), fragment)
}

type realAgent struct {
	client *agentrt.Client
	out    *output
	gate   string
}

func (a *realAgent) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(a.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func startRealAgentAt(t *testing.T, stage string, passes ...int) *realAgent {
	t.Helper()
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	entry, err := filepath.Abs(sidecarEntry)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "taskto-conv-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	config := filepath.Join(dir, "providers.json")
	if err := os.WriteFile(config, []byte(`{"providers":[{"id":"script","kind":"script"},{"id":"backup","kind":"script"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &realAgent{out: &output{}, gate: filepath.Join(dir, "gate")}
	socket := filepath.Join(dir, "agent.sock")
	cmd := exec.Command("node", entry)
	cmd.Env = append(os.Environ(),
		"TASKTO_AGENT_SOCKET="+socket,
		"TASKTO_AGENT_DB="+filepath.Join(dir, "agent.db"),
		"TASKTO_AGENT_PROVIDERS="+config,
		"TASKTO_AGENT_TEST_CONTINUE_GATE="+a.gate,
		"TASKTO_AGENT_TEST_CONTINUE_STAGE="+stage,
	)
	if len(passes) > 0 {
		cmd.Env = append(cmd.Env, fmt.Sprintf("TASKTO_AGENT_TEST_CONTINUE_PASS=%d", passes[0]))
	}
	cmd.Stderr = a.out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	a.client = agentrt.New(socket)
	waitFor(t, "the sidecar to answer", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return a.client.Healthy(ctx) == nil
	})
	return a
}

func lastEntryOf(t *testing.T, c *agentrt.Client, id int64) int64 {
	t.Helper()
	raw, err := c.Entries(t.Context(), id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &page); err != nil || len(page.Entries) == 0 {
		t.Fatalf("entries %s: %v", raw, err)
	}
	return page.Entries[len(page.Entries)-1].ID
}

func (e *env) countRows(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

type failedConversation struct {
	e     *env
	agent *realAgent
	owner *client
	ws    int64
	c     Conversation
	id    int64
	after int64
	retry map[string]any
	clock *testClock
	sch   *schedule.Service
}

func (f *failedConversation) runJobs() {
	f.e.t.Helper()
	f.clock.advance(time.Minute)
	f.sch.RunDue(f.e.t.Context())
}

func (f *failedConversation) touches() int {
	f.e.t.Helper()
	return f.e.countRows(`SELECT COUNT(*) FROM touches WHERE conversation_id = ?`, f.c.ID)
}

func (f *failedConversation) restart() *schedule.Service {
	f.e.t.Helper()
	f.e.svc.endStreams()
	svc := New(f.e.db, f.e.svc.agent)
	svc.admitLimit, svc.admitMargin = f.e.svc.admitLimit, f.e.svc.admitMargin
	sch := schedule.New(f.e.db, access.New(f.e.db, nil), schedule.Options{Clock: f.clock.now})
	if err := svc.EnableSettling(sch); err != nil {
		f.e.t.Fatal(err)
	}
	closeWithTest(f.e.t, svc)
	return sch
}

func (f *failedConversation) mustBe(states ...string) {
	f.e.t.Helper()
	if got := f.states(); !slices.Equal(got, states) {
		f.e.t.Fatalf("the attempts are %v, want %v", got, states)
	}
}

func (f *failedConversation) states() []string {
	f.e.t.Helper()
	rows, err := f.e.db.Query(`SELECT state FROM continue_attempts WHERE conversation_id = ? ORDER BY created_at, rowid`, f.c.ID)
	if err != nil {
		f.e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			f.e.t.Fatal(err)
		}
		out = append(out, state)
	}
	return out
}

func (f *failedConversation) transcript() string {
	f.e.t.Helper()
	raw, err := f.agent.client.Entries(f.e.t.Context(), f.id, 0, 100)
	if err != nil {
		f.e.t.Fatal(err)
	}
	return string(raw)
}

func (f *failedConversation) lastEntry() int64 {
	f.e.t.Helper()
	return lastEntryOf(f.e.t, f.agent.client, f.id)
}

func newFailedConversation(t *testing.T) *failedConversation {
	t.Helper()
	return newFailedConversationAt(t, "before-write")
}

func newFailedConversationAt(t *testing.T, stage string, passes ...int) *failedConversation {
	t.Helper()
	a := startRealAgentAt(t, stage, passes...)
	e := newEnv(t, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return Client(a.client), nil }
	e.svc.admitLimit, e.svc.admitMargin = 600*time.Millisecond, 100*time.Millisecond
	e.runnable[1].Models[0].ID = "script-1"
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	id := c.agentIDForTest(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	state, err := a.client.Model(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := a.client.Submit(ctx, id, agentrt.Input{Content: "fail:script", ExpectRevision: &state.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if settled, err := a.client.Wait(ctx, failed); err != nil || settled.Status != "unanswered" {
		t.Fatalf("the failing request settled %+v: %v", settled, err)
	}
	for _, q := range []string{
		`CREATE TABLE touches (conversation_id INTEGER NOT NULL)`,
		`CREATE TRIGGER count_touches AFTER UPDATE OF updated_at ON conversations BEGIN INSERT INTO touches VALUES (NEW.id); END`,
	} {
		if _, err := e.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	clock := &testClock{}
	sch := schedule.New(e.db, access.New(e.db, nil), schedule.Options{Clock: clock.now})
	if err := e.svc.EnableSettling(sch); err != nil {
		t.Fatal(err)
	}
	f := &failedConversation{e: e, agent: a, owner: owner, ws: ws, c: c, id: id, clock: clock, sch: sch}
	f.after = f.lastEntry()
	f.retry = e.continueBody("backup", "script-1", f.after)
	return f
}

func (f *failedConversation) base() string { return path(f.ws, fmt.Sprintf("/%d", f.c.ID)) }

func (f *failedConversation) continueTimesOut() {
	f.e.t.Helper()
	rec := f.owner.expect(http.StatusServiceUnavailable, http.MethodPost, f.base()+"/continue", f.retry)
	if code := apiErrorCode(f.e.t, rec.Body.Bytes()); code != string(apierr.CodeAgentNotReady) {
		f.e.t.Fatalf("the continue answered 503 %q, want %q", code, apierr.CodeAgentNotReady)
	}
	if !f.agent.out.has("test: the continue is waiting before its commit") {
		f.e.t.Fatal("the continue never reached the sidecar")
	}
}

func (f *failedConversation) lateContinueMustHaveAdmittedNothing(before string) {
	f.e.t.Helper()
	f.agent.release(f.e.t)
	waitFor(f.e.t, "the sidecar to end the late continue", func() bool { return f.agent.out.has("test: the continue ended") })
	if got := f.transcript(); got != before {
		f.e.t.Fatalf("a continue that reached the sidecar after its 503 changed the conversation:\n%s\n%s", before, got)
	}
	state, err := f.agent.client.Model(f.e.t.Context(), f.id)
	if err != nil || state.Provider != "script" {
		f.e.t.Fatalf("the model is %+v, %v after the late continue; want script", state, err)
	}
	if n := f.e.countRows(`SELECT COUNT(*) FROM agent_usage_daily WHERE workspace_id = ? AND source = 'agent' AND engine = 'backup'`, f.ws); n != 0 {
		f.e.t.Fatalf("%d usage rows for a reply that was never admitted", n)
	}
}

func TestRealAgentAContinueThatReachesTheSidecarAfterItsAnswerOf503AdmitsNothingAfterAnArchive(t *testing.T) {
	f := newFailedConversation(t)
	before := f.transcript()
	f.continueTimesOut()

	archived := decode[Conversation](t, f.owner.expect(http.StatusOK, http.MethodPatch, f.base(), map[string]any{"archived": true}))
	if archived.ArchivedAt == nil {
		t.Fatal("the archive did not take effect")
	}
	fresh := f.owner.expect(http.StatusConflict, http.MethodPost, f.base()+"/continue", f.retry)
	if code := apiErrorCode(t, fresh.Body.Bytes()); code != string(apierr.CodeConversationArchived) {
		t.Fatalf("a fresh continue of the archived conversation answered %q", code)
	}
	if _, err := f.e.db.Exec(`DELETE FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); err != nil {
		t.Fatal(err)
	}
	f.lateContinueMustHaveAdmittedNothing(before)
	if n := f.e.countRows(`SELECT COUNT(*) FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); n != 0 {
		t.Fatalf("the conversation was queued for indexing %d times for a reply that was never admitted", n)
	}
}

func TestRealAgentALateContinueLeavesNeitherAReplyNorMissingSearchAndUsageRecords(t *testing.T) {
	f := newFailedConversation(t)
	before := f.transcript()
	f.continueTimesOut()
	if _, err := f.e.db.Exec(`DELETE FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); err != nil {
		t.Fatal(err)
	}
	f.lateContinueMustHaveAdmittedNothing(before)
	if n := f.e.countRows(`SELECT COUNT(*) FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); n != 0 {
		t.Fatalf("the conversation was queued for indexing %d times for a reply that was never admitted", n)
	}
}

func TestRealAgentAContinueThatIsAnsweredInTimeIsAdmittedWithItsSearchAndUsageRecords(t *testing.T) {
	f := newFailedConversation(t)
	f.agent.release(t)
	if _, err := f.e.db.Exec(`DELETE FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); err != nil {
		t.Fatal(err)
	}
	rec := f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/continue", f.retry)
	got := decode[SubmissionReply](t, rec)
	if got.Model.Provider != "backup" {
		t.Fatalf("the continue ran on %+v, want backup", got.Model)
	}
	waitFor(t, "the continued reply's usage", func() bool {
		return f.usageTokens() == oneReplyUsage
	})
	waitFor(t, "the continued reply to be queued for indexing", func() bool {
		return f.e.countRows(`SELECT COUNT(*) FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID) == 1
	})
	if f.lastEntry() == f.after {
		t.Fatal("the continue added no reply")
	}
}

func (f *failedConversation) bookkeeping() (usage, search int) {
	f.e.t.Helper()
	return f.usageTokens(), f.e.countRows(`SELECT COUNT(*) FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID)
}

const oneReplyUsage = 5

func (f *failedConversation) usageTokens() int {
	f.e.t.Helper()
	return f.e.countRows(`SELECT COALESCE(SUM(input_tokens + output_tokens + turns), 0) FROM agent_usage_daily WHERE workspace_id = ? AND source = 'agent' AND engine = 'backup'`, f.ws)
}

func (f *failedConversation) mustRecordTheReplyOnce() {
	f.e.t.Helper()
	waitFor(f.e.t, "the reply's usage and search records", func() bool {
		usage, search := f.bookkeeping()
		return usage == oneReplyUsage && search == 1
	})
	time.Sleep(500 * time.Millisecond)
	if usage, search := f.bookkeeping(); usage != oneReplyUsage || search != 1 {
		f.e.t.Fatalf("the reply's usage is %d and its search records %d, want %d and 1: one reply, once", usage, search, oneReplyUsage)
	}
	if f.lastEntry() == f.after {
		f.e.t.Fatal("the continue added no reply")
	}
}

func TestRealAgentAContinueThatLandsAfterItsAnswerOf503IsRecordedOnceAndArchiveLosesNothing(t *testing.T) {
	f := newFailedConversationAt(t, "after-check")
	f.continueTimesOut()
	archived := decode[Conversation](t, f.owner.expect(http.StatusOK, http.MethodPatch, f.base(), map[string]any{"archived": true}))
	if archived.ArchivedAt == nil {
		t.Fatal("the archive did not take effect")
	}
	if _, err := f.e.db.Exec(`DELETE FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); err != nil {
		t.Fatal(err)
	}
	f.mustBe(attemptPending)
	f.agent.release(t)
	waitFor(t, "the sidecar to end the continue", func() bool { return f.agent.out.has("test: the continue ended") })
	f.runJobs()
	f.mustBe(attemptSettled)
	f.mustRecordTheReplyOnce()
}

func TestRealAgentAContinueWhoseAnswerWasLostIsAnsweredAsAdmittedAndRecordedOnce(t *testing.T) {
	f := newFailedConversationAt(t, "before-reply")
	if _, err := f.e.db.Exec(`DELETE FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); err != nil {
		t.Fatal(err)
	}
	rec := f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/continue", f.retry)
	if got := decode[SubmissionReply](t, rec); got.Model.Provider != "backup" || got.SubmissionID == 0 {
		t.Fatalf("the continue whose answer was lost was answered %+v, want the admitted submission on backup", got)
	}
	f.agent.release(t)
	f.mustRecordTheReplyOnce()
}

func TestRealAgentAContinueHeldInsideItsCommitPastItsDeadlineAdmitsNothing(t *testing.T) {
	f := newFailedConversationAt(t, "in-commit")
	before := f.transcript()
	f.continueTimesOut()
	if _, err := f.e.db.Exec(`DELETE FROM search_conversation_queue WHERE conversation_id = ?`, f.c.ID); err != nil {
		t.Fatal(err)
	}
	f.lateContinueMustHaveAdmittedNothing(before)
	if usage, search := f.bookkeeping(); usage != 0 || search != 0 {
		t.Fatalf("usage %d and search %d records for a reply that was never admitted", usage, search)
	}
}

func TestRealAgentARetryAfterARefusedContinueIsNotTakenForTheFirstAndIsRecordedOnce(t *testing.T) {
	f := newFailedConversation(t)
	f.continueTimesOut()
	f.mustBe(attemptRefused)
	if _, err := f.e.db.Exec(`DELETE FROM touches`); err != nil {
		t.Fatal(err)
	}
	f.agent.release(t)
	waitFor(t, "the held continue to end", func() bool { return f.agent.out.has("test: the continue ended") })
	rec := f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/continue", f.retry)
	if got := decode[SubmissionReply](t, rec); got.SubmissionID == 0 {
		t.Fatalf("the retry was answered %+v", got)
	}
	f.mustRecordTheReplyOnce()
	f.mustBe(attemptRefused, attemptSettled)
	if n := f.touches(); n != 2 {
		t.Fatalf("the conversation was marked updated %d times for one reply, want 2", n)
	}
}

func TestRealAgentARetryThatTimesOutAfterAnAdmittedContinueIsRefusedNotAnsweredWithItsSubmission(t *testing.T) {
	f := newFailedConversationAt(t, "before-write", 1)
	first := f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/continue", f.retry)
	if decode[SubmissionReply](t, first).SubmissionID == 0 {
		t.Fatal("the first continue was not admitted")
	}
	f.mustRecordTheReplyOnce()
	f.mustBe(attemptSettled)
	f.continueTimesOut()
	f.mustBe(attemptSettled, attemptRefused)
	f.agent.release(t)
	waitFor(t, "the held retry to end", func() bool { return f.agent.out.has("test: the continue ended") })
	f.runJobs()
	f.mustRecordTheReplyOnce()
	f.mustBe(attemptSettled, attemptRefused)
	if n := f.touches(); n != 2 {
		t.Fatalf("the conversation was marked updated %d times for one reply, want 2", n)
	}
}

func TestRealAgentAContinueAdmittedAfterItsAnswerOf503IsSettledAfterARestartAndAModelChange(t *testing.T) {
	f := newFailedConversationAt(t, "after-check")
	f.continueTimesOut()
	f.mustBe(attemptPending)
	f.agent.release(t)
	waitFor(t, "the sidecar to end the continue", func() bool { return f.agent.out.has("test: the continue ended") })
	waitFor(t, "the continued reply to end", func() bool {
		return f.owner.do(http.MethodPut, f.base()+"/model", map[string]any{"provider": "script", "model_id": "script-1"}).Code == http.StatusOK
	})
	if _, err := f.e.db.Exec(`DELETE FROM touches`); err != nil {
		t.Fatal(err)
	}
	sch := f.restart()
	f.clock.advance(time.Minute)
	sch.RunDue(t.Context())
	f.mustBe(attemptSettled)
	f.mustRecordTheReplyOnce()
	if n := f.touches(); n != 2 {
		t.Fatalf("the conversation was marked updated %d times for one reply, want 2", n)
	}
	f.clock.advance(time.Hour)
	sch.RunDue(t.Context())
	f.mustRecordTheReplyOnce()
}

type lookupGate struct {
	Runtime
	down atomic.Bool
}

func (l *lookupGate) Attempt(ctx context.Context, conversation int64, attempt string) (agentrt.Admission, bool, error) {
	if l.down.Load() {
		return agentrt.Admission{}, false, errors.New("the lookup is down")
	}
	return l.Runtime.Attempt(ctx, conversation, attempt)
}

func TestRealAgentAPendingAttemptTheRuntimeNeverAdmittedIsNotSettledWithTheSubmissionOfALaterRetry(t *testing.T) {
	f := newFailedConversation(t)
	gate := &lookupGate{Runtime: Client(f.agent.client)}
	f.e.svc.agent = func(context.Context) (Runtime, error) { return gate, nil }
	gate.down.Store(true)
	f.continueTimesOut()
	f.mustBe(attemptPending)
	f.agent.release(t)
	waitFor(t, "the held continue to end", func() bool { return f.agent.out.has("test: the continue ended") })
	rec := f.owner.expect(http.StatusAccepted, http.MethodPost, f.base()+"/continue", f.retry)
	if got := decode[SubmissionReply](t, rec); got.SubmissionID == 0 {
		t.Fatalf("the retry was answered %+v", got)
	}
	f.mustRecordTheReplyOnce()
	gate.down.Store(false)
	f.runJobs()
	f.mustBe(attemptRefused, attemptSettled)
	f.mustRecordTheReplyOnce()
	if n := f.touches(); n != 2 {
		t.Fatalf("the conversation was marked updated %d times for one reply, want 2: the first attempt must be read by its own id", n)
	}
}

type lostRealAnswer struct {
	Runtime
	mu        sync.Mutex
	lose      int
	submitted int64
}

func (l *lostRealAnswer) Submit(ctx context.Context, conversation int64, in agentrt.Input) (int64, error) {
	submission, err := l.Runtime.Submit(ctx, conversation, in)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil && l.lose > 0 {
		l.lose--
		l.submitted = submission
		return 0, errors.New("the answer was lost")
	}
	return submission, err
}

type gatedRealCreate struct {
	Runtime
	inside  atomic.Int64
	release chan struct{}
	once    sync.Once
}

func newGatedRealCreate(rt Runtime) *gatedRealCreate {
	return &gatedRealCreate{Runtime: rt, release: make(chan struct{})}
}

func (g *gatedRealCreate) open() { g.once.Do(func() { close(g.release) }) }

func (g *gatedRealCreate) CreateConversationOn(ctx context.Context, model agentrt.ModelRef) (int64, error) {
	return g.CreateConversationKeyed(ctx, model, "")
}

func (g *gatedRealCreate) CreateConversationKeyed(ctx context.Context, model agentrt.ModelRef, key string) (int64, error) {
	g.inside.Add(1)
	defer g.inside.Add(-1)
	select {
	case <-g.release:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	return g.Runtime.CreateConversationKeyed(ctx, model, key)
}

func realServerStart(t *testing.T, key string) (*env, *realAgent, Start) {
	t.Helper()
	a := startRealAgentAt(t, "before-write")
	e := newEnv(t, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return Client(a.client), nil }
	owner, workspace := e.setup()
	return e, a, Start{Workspace: workspace, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: key, RoutineID: 3}}
}

func (a *realAgent) mustHoldOneConversationWithOneTurn(t *testing.T, submission int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	listed, err := a.client.Conversations(ctx)
	if err != nil || len(listed) != 1 {
		t.Fatalf("the sidecar holds %d conversations, want 1: %+v, %v", len(listed), listed, err)
	}
	if settled, err := a.client.Wait(ctx, submission); err != nil || settled.Status == "" {
		t.Fatalf("the submission settled %+v: %v", settled, err)
	}
	messages, err := a.client.Messages(ctx, listed[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	users := 0
	for _, m := range messages {
		if m.Role == "user" {
			users++
		}
	}
	if users != 1 {
		t.Fatalf("the conversation holds %d user messages, want 1: %+v", users, messages)
	}
}

func TestRealAgentARepeatedRequestIDOfAStartIsTheSameSubmissionAndOneTurn(t *testing.T) {
	e, a, st := realServerStart(t, "routine-run:301")
	first, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	if second.Conversation.ID != first.Conversation.ID || second.Submission != first.Submission {
		t.Fatalf("the retry = %+v, the first start = %+v", second, first)
	}
	a.mustHoldOneConversationWithOneTurn(t, first.Submission)
}

func TestRealAgentARetriedStartLeavesACompletedConversationCompleted(t *testing.T) {
	e, a, st := realServerStart(t, "routine-run:303")
	first, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := a.client.Wait(ctx, first.Submission); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE conversations SET completed = 1 WHERE id = ?`, first.Conversation.ID); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.Start(t.Context(), st)
	if err != nil || again.Submission != first.Submission {
		t.Fatalf("the retried start = %+v, %v; the first = %+v", again, err, first)
	}
	var completed bool
	if err := e.db.QueryRow(`SELECT completed FROM conversations WHERE id = ?`, first.Conversation.ID).Scan(&completed); err != nil || !completed {
		t.Fatalf("after a retried start completed = %v, %v", completed, err)
	}
	in := agentrt.Input{Content: "second", RequestID: "request-created"}
	made, err := a.client.SubmitWithProof(ctx, first.Conversation.agentID, in)
	if err != nil || !made.Created {
		t.Fatalf("a new request = %+v, %v; want created", made, err)
	}
	repeated, err := a.client.SubmitWithProof(ctx, first.Conversation.agentID, in)
	if err != nil || repeated.Created || repeated.SubmissionID != made.SubmissionID {
		t.Fatalf("a repeated request = %+v, %v; want the same submission, not created", repeated, err)
	}
}

func TestRealAgentSubmissionStatusCarriesOnlyTheProofItWasAdmittedWith(t *testing.T) {
	e, a, st := realServerStart(t, "routine-run:304")
	first, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := a.client.Wait(ctx, first.Submission); err != nil {
		t.Fatal(err)
	}
	proof := strings.Repeat("ab", 32)
	proved, err := a.client.SubmitWithProof(ctx, first.Conversation.agentID, agentrt.Input{Content: "proved", RequestID: "delegate:proved", AdmissionProof: proof})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := a.client.SubmitWithProof(ctx, first.Conversation.agentID, agentrt.Input{Content: "plain", RequestID: "delegate:plain"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.client.SubmissionStatus(ctx, proved.SubmissionID); err != nil || got.AdmissionProof != proof || got.RequestID != "delegate:proved" {
		t.Fatalf("the status of the submission made with a proof = %+v, %v", got, err)
	}
	if got, err := a.client.SubmissionStatus(ctx, plain.SubmissionID); err != nil || got.AdmissionProof != "" {
		t.Fatalf("the status of the submission made without one = %+v, %v", got, err)
	}
}

func TestRealAgentARetryAfterALostAnswerFindsTheSubmissionTheRuntimeMade(t *testing.T) {
	e, a, st := realServerStart(t, "routine-run:302")
	lost := &lostRealAnswer{Runtime: Client(a.client), lose: 1}
	e.svc.agent = func(context.Context) (Runtime, error) { return lost, nil }
	if _, err := e.svc.Start(t.Context(), st); !errors.Is(err, ErrRuntimeDown) {
		t.Fatalf("the start whose answer was lost = %v", err)
	}
	retried, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	if lost.submitted == 0 || retried.Submission != lost.submitted {
		t.Fatalf("the retry got submission %d, the runtime made %d", retried.Submission, lost.submitted)
	}
	a.mustHoldOneConversationWithOneTurn(t, retried.Submission)
}

func TestRealAgentConcurrentStartsOfOneKeyLeaveOneConversationWithOneTurn(t *testing.T) {
	const starts = 8
	e, a, st := realServerStart(t, "routine-run:303")
	gate := newGatedRealCreate(Client(a.client))
	t.Cleanup(gate.open)
	e.svc.agent = func(context.Context) (Runtime, error) { return gate, nil }
	begin := make(chan struct{})
	results := make([]startResult, starts)
	var done sync.WaitGroup
	for i := range starts {
		done.Add(1)
		go func() {
			defer done.Done()
			<-begin
			started, err := e.svc.Start(t.Context(), st)
			results[i] = startResult{started, err}
		}()
	}
	close(begin)
	waitFor(t, "every start to be held at the runtime's creation or at the key's lock", func() bool {
		return int(gate.inside.Load())+max(e.usersOfKey(st.Origin.Key)-1, 0) == starts
	})
	gate.open()
	done.Wait()
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("start %d = %v", i, r.err)
		}
		if r.started.Conversation.ID != results[0].started.Conversation.ID || r.started.Submission != results[0].started.Submission {
			t.Fatalf("start %d = %+v, start 0 = %+v", i, r.started, results[0].started)
		}
	}
	a.mustHoldOneConversationWithOneTurn(t, results[0].started.Submission)
}

func TestRealAgentRecordsTheFileGrantBeforeTheReply(t *testing.T) {
	a := startRealAgentAt(t, "")
	f, owner := newFilesEnv(t)
	f.svc.agent = func(context.Context) (Runtime, error) { return Client(a.client), nil }
	current := owner.create(f.ws, nil)
	file := f.file("attachments/.personal/plan.md")
	if res := f.post(owner, current, "read the draft", file); res.code != http.StatusAccepted {
		t.Fatalf("the send = %d %s", res.code, res.body)
	}
	file.Version = "file-version"
	if allowed, err := f.svc.AttachedFile(t.Context(), f.ws, owner.id, current.ID, file); err != nil || !allowed {
		t.Fatalf("the just-admitted attachment was not readable: %v, %v", allowed, err)
	}
}

func TestRealAgentTrashRestoresThenPurgesOnlyTheExpiredConversation(t *testing.T) {
	a := startRealAgentAt(t, "")
	e := newEnv(t, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return Client(a.client), nil }
	owner, ws := e.setup()
	keep := owner.create(ws, nil)
	c := owner.create(ws, nil)
	agentID := c.agentIDForTest(t, e)
	one := trashPath(ws, c.ID)
	body := map[string]any{}
	owner.expect(204, "POST", one+"/trash", body)
	owner.expect(204, "POST", one+"/restore", body)
	owner.expect(200, "GET", one+"/entries", nil)
	owner.expect(204, "POST", one+"/trash", body)
	if err := e.svc.sweepTrash(t.Context(), time.Now().Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.client.Busy(t.Context(), agentID); err == nil {
		t.Fatal("expired conversation survived in runtime")
	}
	owner.expect(200, "GET", trashPath(ws, keep.ID)+"/entries", nil)
}
