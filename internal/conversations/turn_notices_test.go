package conversations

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

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/notifications"
)

type turnRuntime struct {
	*fakeRuntime
	lock     sync.Mutex
	last     int64
	messages []agentrt.RunMessage
	members  map[int64]int64
	runs     []agentrt.SettledRun
	handed   int64
	runsErr  error
	runsHang bool
	queued   map[int64]bool
	onAccept func()
	onRefuse func()
	onRead   func()
}

func (r *turnRuntime) next() int64 {
	r.last += 10
	return r.last
}

func (r *turnRuntime) accept(submission int64, m agentrt.RunMessage) {
	r.lock.Lock()
	defer r.lock.Unlock()
	if _, known := r.members[submission]; known {
		return
	}
	m.ID = r.next()
	r.members[submission] = m.ID
	r.messages = append(r.messages, m)
}

func (r *turnRuntime) took(submission int64, in agentrt.Input) {
	var data struct {
		Author   int64 `json:"author"`
		ByServer bool  `json:"by_server"`
	}
	if in.Entry != nil {
		_ = json.Unmarshal(in.Entry.Data, &data)
	}
	r.accept(submission, agentrt.RunMessage{Author: data.Author, ByServer: data.ByServer, RequestID: in.RequestID})
}

func (r *turnRuntime) SubmitWithProof(ctx context.Context, conv int64, in agentrt.Input) (agentrt.SubmitResult, error) {
	out, err := r.fakeRuntime.SubmitWithProof(ctx, conv, in)
	if err != nil {
		if r.onRefuse != nil {
			r.onRefuse()
		}
		return out, err
	}
	r.took(out.SubmissionID, in)
	if r.onAccept != nil {
		r.onAccept()
	}
	return out, nil
}

func (r *turnRuntime) Continue(ctx context.Context, conv int64, attempt string, revision int64, model agentrt.ModelRef, after int64, opts ...agentrt.ContinueOption) (int64, agentrt.ModelRef, error) {
	sub, admitted, err := r.fakeRuntime.Continue(ctx, conv, attempt, revision, model, after, opts...)
	if err == nil {
		var body agentrt.ContinueBody
		for _, opt := range opts {
			opt(&body)
		}
		r.accept(sub, agentrt.RunMessage{Continued: true, Automatic: body.Automatic})
	}
	return sub, admitted, err
}

func (r *turnRuntime) Runs(ctx context.Context, _, after, _ int64) (agentrt.Runs, error) {
	if r.runsHang {
		<-ctx.Done()
		return agentrt.Runs{}, ctx.Err()
	}
	r.lock.Lock()
	defer r.lock.Unlock()
	if r.runsErr != nil {
		return agentrt.Runs{}, r.runsErr
	}
	out := agentrt.Runs{Messages: slices.Clone(r.messages)}
	for _, run := range r.runs {
		if run.ID > after {
			out.Runs = append(out.Runs, run)
		}
	}
	for _, m := range r.messages {
		out.Pending = out.Pending || m.Run == 0 && !r.queued[m.ID]
	}
	if r.onRead != nil {
		r.onRead()
	}
	return out, nil
}

func (r *turnRuntime) end(state agentrt.SettledRun, submissions ...int64) int64 {
	r.lock.Lock()
	defer r.lock.Unlock()
	state.ID, state.HandedOver = r.next(), r.handed
	state.End, r.handed = r.next(), 0
	for _, submission := range submissions {
		r.join(submission, state.ID)
	}
	r.runs = append(r.runs, state)
	return state.ID
}

func (r *turnRuntime) join(submission, run int64) {
	for i := range r.messages {
		if r.messages[i].ID == r.members[submission] {
			r.messages[i].Run = run
		}
	}
}

type turnEnv struct {
	*attemptEnv
	turns *turnRuntime
	sent  int
}

func turnEnvOf(a *attemptEnv) *turnEnv {
	e := &turnEnv{attemptEnv: a, turns: &turnRuntime{fakeRuntime: a.rt, members: map[int64]int64{}}}
	a.svc.agent = func(context.Context) (Runtime, error) { return e.turns, nil }
	return e
}

func (e *turnEnv) message(content, request string) map[string]string {
	body := map[string]string{"content": content}
	if request != "" {
		body["request_id"] = request
	}
	return body
}

func (e *turnEnv) messages() string { return path(e.ws, fmt.Sprintf("/%d/messages", e.c.ID)) }

func (e *turnEnv) look() { e.lookOn(e.svc) }

func (e *turnEnv) lookOn(s *Service) {
	e.t.Helper()
	if err := s.checkTurnNotices(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *turnEnv) end(state agentrt.SettledRun, ran time.Duration, submissions ...int64) int64 {
	state.EndedAt = e.clock.now().UnixMilli()
	state.StartedAt = state.EndedAt - ran.Milliseconds()
	return e.turns.end(state, submissions...)
}

func (e *turnEnv) endedAt(run int64) time.Time {
	e.t.Helper()
	e.turns.lock.Lock()
	defer e.turns.lock.Unlock()
	i := slices.IndexFunc(e.turns.runs, func(r agentrt.SettledRun) bool { return r.ID == run })
	if i < 0 {
		e.t.Fatalf("run %d didn't end", run)
	}
	return time.UnixMilli(e.turns.runs[i].EndedAt)
}

func (e *turnEnv) handOver() {
	e.turns.lock.Lock()
	defer e.turns.lock.Unlock()
	e.turns.handed = e.turns.next()
}

func (e *turnEnv) front(until time.Time, now bool) {
	e.t.Helper()
	e.exec(`INSERT INTO conversation_run_state (conversation_id, in_front, front_until) VALUES (?1, ?2, ?3)
		ON CONFLICT DO UPDATE SET in_front = ?2, front_until = ?3`, e.c.ID, now, until.UnixMilli())
}

func (e *turnEnv) watched() int {
	return e.count("SELECT count(*) FROM conversation_run_state WHERE watched = 1")
}

func (e *turnEnv) unread() int {
	return e.count("SELECT count(*) FROM notifications WHERE read_at IS NULL")
}

func (e *turnEnv) stands(run int64) bool {
	e.t.Helper()
	ok, err := e.svc.TurnStandsNow(e.t.Context(), e.owner.id, notifications.Ref{Conversation: e.c.ID, ConversationRuntime: e.agent, Run: run})
	if err != nil {
		e.t.Fatal(err)
	}
	return ok
}

func newTurnEnv(t *testing.T) *turnEnv { return turnEnvOf(newAttemptEnv(t)) }

func (e *turnEnv) sendAs(by *client, request string) int64 {
	e.t.Helper()
	rec := by.expect(http.StatusAccepted, "POST", e.messages(), e.message("the private plan", request))
	var reply SendReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		e.t.Fatal(err)
	}
	return reply.SubmissionID
}

func (e *turnEnv) send(by *client) int64 {
	e.t.Helper()
	e.sent++
	return e.sendAs(by, fmt.Sprintf("message-%d", e.sent))
}

func (e *turnEnv) waiting() int {
	return e.count("SELECT count(*) FROM conversation_browser_waits")
}

func (e *turnEnv) told() []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT user_id, kind, ref, dedupe_key FROM notifications WHERE kind IN ('conversation_finished', 'conversation_browser') ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var user int64
		var kind, raw, key string
		if err := rows.Scan(&user, &kind, &raw, &key); err != nil {
			e.t.Fatal(err)
		}
		var ref notifications.Ref
		if err := json.Unmarshal([]byte(raw), &ref); err != nil {
			e.t.Fatal(err)
		}
		if user != e.owner.id || ref.Conversation != e.c.ID || ref.ConversationRuntime != e.agent || strings.Contains(raw+key, "plan") {
			e.t.Fatalf("notice for %d: %s %s", user, raw, key)
		}
		out = append(out, strings.TrimSuffix(kind+" "+ref.Result, " "))
	}
	return out
}

func (e *turnEnv) want(want ...string) {
	e.t.Helper()
	if got := e.told(); strings.Join(got, ",") != strings.Join(want, ",") {
		e.t.Fatalf("told %q, want %q", got, want)
	}
}

func (e *turnEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(query, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *turnEnv) updateTriggers() []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'conversations' AND sql LIKE '%UPDATE OF workspace_id, owner_id%'`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, name)
	}
	return out
}

func (e *turnEnv) assistantStart() {
	e.t.Helper()
	e.exec(`UPDATE conversations SET account_tools = 'never' WHERE id = ?`, e.c.ID)
	if n := e.count(`SELECT count(*) FROM assistant_starts`); n != 0 {
		e.t.Fatal("the start is still on record")
	}
}

var (
	turnDone    = agentrt.SettledRun{Status: "done"}
	turnFailed  = agentrt.SettledRun{Status: "unanswered", Reason: "model_error"}
	turnStopped = agentrt.SettledRun{Status: "unanswered", Reason: "aborted"}
	turnLimited = agentrt.SettledRun{Status: "done", Outcome: "limit"}
)

const longEnough = longTurn + time.Second

func TestALongTurnTellsItsOwnerOnceHowItEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		ran   time.Duration
		state agentrt.SettledRun
		want  []string
	}{
		"short":                              {longTurn - time.Second, turnDone, nil},
		"short and failed":                   {time.Minute, turnFailed, nil},
		"just long enough":                   {longTurn, turnDone, []string{"conversation_finished finished"}},
		"model error":                        {longEnough, turnFailed, []string{"conversation_finished failed"}},
		"coding agent failed with an answer": {longEnough, agentrt.SettledRun{Status: "done", Outcome: "failed"}, []string{"conversation_finished failed"}},
		"limit that does not go on":          {longEnough, turnLimited, []string{"conversation_finished failed"}},
		"stopped":                            {longEnough, turnStopped, []string{"conversation_finished stopped"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			e.look()
			e.want()
			e.end(tc.state, tc.ran, sub)
			e.look()
			svc, _ := e.restart()
			e.lookOn(svc)
			e.look()
			e.want(tc.want...)
		})
	}
}

func TestATurnWhoseStartIsUnknownIsNotTold(t *testing.T) {
	e := newTurnEnv(t)
	state := turnDone
	state.EndedAt = e.clock.now().UnixMilli()
	e.turns.end(state, e.send(e.owner))
	e.look()
	e.want()
}

func TestTheRuntimeIsAskedOnlyAboutChatsWithSomethingLeft(t *testing.T) {
	e := newTurnEnv(t)
	reads := 0
	e.turns.onRead = func() { reads++ }
	e.look()
	if reads != 0 {
		t.Fatal("a chat nobody wrote in was looked at")
	}
	sub := e.send(e.owner)
	e.clock.advance(time.Hour)
	e.look()
	if e.watched() != 1 {
		t.Fatal("a chat that still runs isn't watched")
	}
	e.end(turnDone, time.Second, sub)
	e.look()
	if e.watched() != 0 {
		t.Fatal("a chat with nothing left is still watched")
	}
	reads = 0
	e.look()
	if reads != 0 {
		t.Fatal("a chat with nothing left was looked at")
	}
	e.send(e.owner)
	if e.watched() != 1 {
		t.Fatal("the next message isn't watched")
	}
}

func TestAMessageOnItsWayKeepsTheChatWatched(t *testing.T) {
	e := newTurnEnv(t)
	e.admissionEndsAfterTheRuntimeReturns()
	e.turns.onRefuse = func() {
		e.look()
		e.clock.advance(turnNoticeUnsent - time.Second)
		e.look()
	}
	e.rt.submitErr = errors.New("the answer was lost")
	e.owner.do("POST", e.messages(), e.message("hi", "one"))
	if e.watched() != 1 {
		t.Fatal("a chat is forgotten while its message may still arrive")
	}
	e.clock.advance(2 * time.Second)
	e.look()
	if e.watched() != 0 {
		t.Fatal("a message that never arrived is looked for forever")
	}
}

func TestAMarkMadeDuringALookIsKept(t *testing.T) {
	e := newTurnEnv(t)
	e.end(turnDone, time.Second, e.send(e.owner))
	e.clock.advance(time.Hour)
	e.turns.onRead = func() {
		e.turns.onRead = nil
		if err := e.svc.watchRuns(t.Context(), e.db, e.c.ID); err != nil {
			t.Error(err)
		}
		e.clock.advance(time.Hour)
	}
	e.look()
	if e.watched() != 1 {
		t.Fatal("the look dropped a mark that was newer than what it read")
	}
}

func TestAMessageWhoseChatCannotBeWatchedIsNotSent(t *testing.T) {
	e := newTurnEnv(t)
	e.exec(`CREATE TRIGGER no_record BEFORE INSERT ON conversation_run_state BEGIN SELECT RAISE(ABORT, 'no'); END`)
	rec := e.owner.do("POST", e.messages(), e.message("hi", "one"))
	if rec.Code < 500 || len(e.rt.inputs[e.agent]) != 0 {
		t.Fatalf("answered %d with %d messages sent", rec.Code, len(e.rt.inputs[e.agent]))
	}
	if got := e.continueOnBackup(); got.code < 500 || len(e.turns.messages) != 0 {
		t.Fatalf("a continue answered %d", got.code)
	}
}

func TestATurnThatEndedWhileTheServerWasDownIsToldByItsOwnLength(t *testing.T) {
	for ran, want := range map[time.Duration][]string{time.Minute: nil, longEnough: {"conversation_finished finished"}} {
		e := newTurnEnv(t)
		sub := e.send(e.owner)
		e.clock.advance(ran)
		e.end(turnDone, ran, sub)
		e.clock.advance(time.Hour)
		svc, _ := e.restart()
		e.lookOn(svc)
		e.want(want...)
	}
}

func TestARunBeforeTheChatWasWatchedIsNotTold(t *testing.T) {
	e := newTurnEnv(t)
	e.turns.accept(1, agentrt.RunMessage{Author: e.owner.id})
	e.end(turnDone, longEnough, 1)
	e.clock.advance(time.Second)
	if err := e.svc.watchRuns(t.Context(), e.db, e.c.ID); err != nil {
		t.Fatal(err)
	}
	e.look()
	e.want()
}

func TestALookThatIsBehindHandlesNoRunAgain(t *testing.T) {
	e := newTurnEnv(t)
	e.end(turnDone, longEnough, e.send(e.owner))
	behind, err := e.svc.watchedChats(t.Context())
	if err != nil || len(behind) != 1 {
		t.Fatalf("%d chats are watched, %v", len(behind), err)
	}
	e.look()
	e.exec("DELETE FROM notifications")
	e.exec("DELETE FROM conversation_run_notices")
	if err := e.svc.lookAtRuns(t.Context(), behind[0]); err != nil {
		t.Fatal(err)
	}
	e.want()
}

func TestAMessageThatJoinsARunLateMakesNoSecondNotice(t *testing.T) {
	e := newTurnEnv(t)
	first := e.send(e.owner)
	late := e.send(e.owner)
	e.clock.advance(time.Second)
	run := e.end(turnDone, longEnough, first)
	e.look()
	e.want("conversation_finished finished")
	e.turns.lock.Lock()
	e.turns.join(late, run)
	e.turns.lock.Unlock()
	e.look()
	e.want("conversation_finished finished")
	e.exec("DELETE FROM notifications")
	e.look()
	e.want()
}

func TestTurnsThatEndBetweenTwoLooksKeepTheirOwnResults(t *testing.T) {
	e := newTurnEnv(t)
	first, second := e.send(e.owner), e.send(e.owner)
	e.clock.advance(time.Hour)
	e.end(turnFailed, longEnough, first)
	e.clock.advance(time.Second)
	e.end(turnDone, time.Second, second)
	e.look()
	e.want("conversation_finished failed")
}

func TestAHandOverBelongsToTheRunThatMadeIt(t *testing.T) {
	e := newTurnEnv(t)
	first, second := e.send(e.owner), e.send(e.owner)
	e.end(turnDone, longEnough, first)
	e.handOver()
	run := e.end(turnDone, time.Second, second)
	e.look()
	e.want("conversation_finished finished", "conversation_browser")
	if n := e.count("SELECT count(*) FROM conversation_browser_waits WHERE run_id = ?", run); n != 1 || e.waiting() != 1 {
		t.Fatal("the wrong run waits for its owner")
	}
}

func TestAHandOverBeforeALimitIsToldWhenTheReplyEnds(t *testing.T) {
	for _, tc := range []struct{ answered, looked bool }{{false, true}, {false, false}, {true, true}} {
		a, w, _ := limitEnv(t)
		e := turnEnvOf(a)
		sub := e.send(e.owner)
		e.handOver()
		if err := e.svc.WaitForLimit(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		e.end(turnLimited, time.Second, sub)
		if tc.looked {
			e.look()
		}
		e.want()
		e.clock.advance(2 * time.Hour)
		e.sch.RunDue(t.Context())
		joined := []int64{3001}
		if tc.answered {
			joined = append(joined, e.send(e.owner))
		}
		run := e.end(turnDone, time.Second, joined...)
		e.look()
		if tc.answered {
			e.want()
			continue
		}
		e.want("conversation_browser")
		if e.waiting() != 1 || !e.stands(run) {
			t.Fatal("the hand-over isn't on record as waiting")
		}
	}
}

func TestAReplayedRequestChangesNothing(t *testing.T) {
	e := newTurnEnv(t)
	for _, request := range []string{"one", ".", "..", "continue:x"} {
		sub := e.sendAs(e.owner, request)
		e.handOver()
		run := e.end(turnDone, time.Second, sub)
		e.look()
		waiting, unread := e.waiting(), e.unread()
		if again := e.sendAs(e.owner, request); again != sub {
			t.Fatalf("the replay is submission %d", again)
		}
		e.look()
		if e.waiting() != waiting || e.unread() != unread || waiting != 1 || !e.stands(run) {
			t.Fatal("a replay ended the hand-over")
		}
	}
	e.want("conversation_browser", "conversation_browser", "conversation_browser", "conversation_browser")
}

func TestTheSameMessageSentTwiceAtOnceIsToldOnce(t *testing.T) {
	e := newTurnEnv(t)
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() {
			if rec := e.owner.do("POST", e.messages(), e.message("hi", "one")); rec.Code != http.StatusAccepted {
				t.Errorf("answered %d", rec.Code)
			}
		})
	}
	both.Wait()
	e.end(turnDone, longEnough, 1001)
	for range 4 {
		both.Go(func() {
			if err := e.svc.checkTurnNotices(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	both.Wait()
	e.want("conversation_finished finished")
}

func TestARefusedSendHidesNothing(t *testing.T) {
	e := newTurnEnv(t)
	run := e.end(turnDone, longEnough, e.send(e.owner))
	e.clock.advance(time.Second)
	e.rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: "busy"}
	e.turns.onRefuse = e.look
	if rec := e.owner.do("POST", e.messages(), e.message("hi", "two")); rec.Code != http.StatusConflict {
		t.Fatalf("answered %d", rec.Code)
	}
	e.look()
	e.want("conversation_finished finished")
	if e.unread() != 1 || !e.stands(run) {
		t.Fatal("a refused message settled the notice")
	}
}

func TestARefusedContinueLeavesTheFailureUnread(t *testing.T) {
	e := newTurnEnv(t)
	run := e.end(turnFailed, longEnough, e.send(e.owner))
	e.look()
	e.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: "moved"}
	if got := e.continueOnBackup(); got.code == http.StatusAccepted {
		t.Fatal("the continue was taken")
	}
	e.look()
	if e.unread() != 1 || !e.stands(run) {
		t.Fatal("a refused continue settled the notice")
	}
}

func TestAMessageTakenAtItsSecondTryAnswersWhatEndedBefore(t *testing.T) {
	e := newTurnEnv(t)
	e.admissionEndsAfterTheRuntimeReturns()
	first := e.send(e.owner)
	e.rt.submitErr = &agentrt.StatusError{Code: http.StatusServiceUnavailable}
	e.owner.do("POST", e.messages(), e.message("hi", "again"))
	e.clock.advance(time.Second)
	run := e.end(turnDone, longEnough, first)
	e.look()
	e.want("conversation_finished finished")
	e.clock.advance(time.Second)
	e.rt.submitErr = nil
	e.sendAs(e.owner, "again")
	if e.stands(run) {
		t.Fatal("the turn is still news after its owner wrote")
	}
	e.look()
	if e.unread() != 0 {
		t.Fatal("the notice is still unread after its owner wrote")
	}
}

func TestAnAnswerReadsOnlyTheNoticesOfTheRunsItAnswers(t *testing.T) {
	e := newTurnEnv(t)
	first := e.end(turnDone, longEnough, e.send(e.owner))
	e.look()
	second := e.send(e.owner)
	e.turns.onAccept = func() {
		e.turns.onAccept = nil
		e.handOver()
		e.end(turnDone, time.Second, second+1)
		e.look()
	}
	e.end(turnFailed, longEnough, second)
	e.send(e.owner)
	e.look()
	e.want("conversation_finished finished", "conversation_browser")
	if e.stands(first) || e.unread() != 1 || e.waiting() != 1 {
		t.Fatalf("%d unread, %d waiting", e.unread(), e.waiting())
	}
}

func TestAParticipantsMessageTellsNobody(t *testing.T) {
	e := newTurnEnv(t)
	guest := e.invite(e.owner, e.ws, "guest@example.com")
	e.owner.expect(http.StatusOK, "PUT", path(e.ws, fmt.Sprintf("/%d/members/%d", e.c.ID, guest.id)), map[string]string{"role": RoleParticipant})
	theirs := e.sendAs(guest, "guests")
	e.sendAs(e.owner, "guests")
	e.end(turnDone, longEnough, theirs)
	e.look()
	e.want()
	mine := e.send(e.owner)
	run := e.end(turnDone, longEnough, mine, e.sendAs(guest, "steered"))
	e.clock.advance(time.Second)
	e.sendAs(guest, "after")
	e.look()
	e.want("conversation_finished finished")
	if !e.stands(run) {
		t.Fatal("a participant's message answered for the owner")
	}
}

func TestNothingIsToldOfARunItsOwnerSaw(t *testing.T) {
	for _, browser := range []bool{false, true} {
		for name, tc := range map[string]struct {
			until time.Duration
			now   bool
			want  int
		}{"in front": {-time.Hour, true, 0}, "in front when it ended": {0, false, 0}, "left before it ended": {-time.Millisecond, false, 1}} {
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			if browser {
				e.handOver()
			}
			run := e.end(turnDone, longEnough, sub)
			e.front(e.endedAt(run).Add(tc.until), tc.now)
			e.clock.advance(time.Minute)
			e.look()
			if len(e.told()) != tc.want || browser != (e.waiting() == 1) || e.stands(run) != (tc.want == 1) {
				t.Fatalf("%s, hand-over %v: told %v, %d wait", name, browser, e.told(), e.waiting())
			}
		}
	}
}

func TestABrowserHandOverIsToldOnceInPlaceOfTheEnd(t *testing.T) {
	for name, ran := range map[string]time.Duration{"short": time.Second, "long": longEnough} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			e.handOver()
			e.look()
			e.want()
			e.end(turnDone, ran, sub)
			e.look()
			svc, _ := e.restart()
			e.lookOn(svc)
			e.want("conversation_browser")
			if e.waiting() != 1 {
				t.Fatal("the hand-over isn't on record as waiting")
			}
			e.exec(`INSERT INTO notifications (user_id, workspace_id, kind, ref, dedupe_key) SELECT user_id, workspace_id, kind, ref, 'another chat' FROM notifications`)
			e.send(e.owner)
			e.look()
			if e.waiting() != 0 || e.unread() != 1 {
				t.Fatal("the hand-over still waits after the owner wrote")
			}
		})
	}
}

func TestAStoppedHandOverDoesNotWait(t *testing.T) {
	e := newTurnEnv(t)
	sub := e.send(e.owner)
	e.handOver()
	e.end(turnStopped, time.Second, sub)
	e.look()
	e.want()
	if e.waiting() != 0 {
		t.Fatal("a stopped turn still waits")
	}
}

func TestAnAnswerBeforeTheNextLookLeavesNothingToTell(t *testing.T) {
	for _, browser := range []bool{false, true} {
		for _, continued := range []bool{false, true} {
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			if browser {
				e.handOver()
			}
			e.end(turnFailed, longEnough, sub)
			e.clock.advance(time.Second)
			if continued {
				if got := e.continueOnBackup(); got.code != http.StatusAccepted {
					t.Fatalf("continue answered %d %s", got.code, got.body)
				}
			} else {
				e.send(e.owner)
			}
			e.look()
			e.want()
			if e.waiting() != 0 {
				t.Fatal("an answered hand-over waits")
			}
		}
	}
}

func TestAMessageQueuedDuringATurnDoesNotHideItsEnd(t *testing.T) {
	e := newTurnEnv(t)
	sub := e.send(e.owner)
	e.send(e.owner)
	e.clock.advance(longEnough)
	run := e.end(turnDone, longEnough, sub)
	e.look()
	e.want("conversation_finished finished")
	if !e.stands(run) {
		t.Fatal("a message from before the end answered it")
	}
}

func TestOnlyTheOwnersOwnMessagesAreTracked(t *testing.T) {
	origin := func(kind, key string) func(*turnEnv) {
		return func(e *turnEnv) {
			e.exec(`DROP TRIGGER IF EXISTS conversation_origin_immutable`)
			for _, name := range e.updateTriggers() {
				e.exec(`DROP TRIGGER "` + name + `"`)
			}
			e.exec(`UPDATE conversations SET origin = ?, origin_kind = ? WHERE id = ?`, key, kind, e.c.ID)
		}
	}
	for name, tc := range map[string]struct {
		prepare func(*turnEnv)
		message agentrt.RunMessage
		want    []string
	}{
		"a chat of their own":             {want: []string{"conversation_finished finished"}},
		"a chat a routine left behind":    {prepare: origin("routine", "routine-run:41"), want: []string{"conversation_finished finished"}},
		"a chat shared with a viewer":     {prepare: (*turnEnv).view, want: []string{"conversation_finished finished"}},
		"an app's chat":                   {prepare: origin("app", "app:1")},
		"a child chat":                    {prepare: origin("child", "child:1")},
		"a chat an assistant asked for":   {prepare: (*turnEnv).assistantStart},
		"a run the server started":        {message: agentrt.RunMessage{RequestID: "other"}},
		"a routine's run":                 {message: agentrt.RunMessage{Author: -1, ByServer: true, RequestID: "origin:routine-run:41"}},
		"a computer's job that has ended": {message: agentrt.RunMessage{Author: -1, RequestID: jobRequestPrefix + "1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTurnEnv(t)
			if tc.prepare != nil {
				tc.prepare(e)
			}
			if err := e.svc.watchRuns(t.Context(), e.db, e.c.ID); err != nil {
				t.Fatal(err)
			}
			joined := []int64{1}
			switch {
			case tc.message.RequestID == "":
				e.turns.accept(1, agentrt.RunMessage{Author: e.owner.id, RequestID: "mine"})
			case strings.HasPrefix(tc.message.RequestID, jobRequestPrefix):
				tc.message.Author = e.owner.id
				e.turns.accept(1, tc.message)
			default:
				if tc.message.Author != 0 {
					tc.message.Author = e.owner.id
				}
				e.turns.accept(1, tc.message)
				e.turns.accept(2, agentrt.RunMessage{Author: e.owner.id, RequestID: "steered"})
				joined = append(joined, 2)
			}
			e.end(turnDone, longEnough, joined...)
			e.look()
			e.want(tc.want...)
		})
	}
}

func (e *turnEnv) view() {
	e.t.Helper()
	viewer := e.invite(e.owner, e.ws, "viewer@example.com")
	e.owner.expect(http.StatusOK, "PUT", path(e.ws, fmt.Sprintf("/%d/members/%d", e.c.ID, viewer.id)), map[string]string{"role": "viewer"})
}

func TestAReplyThatGoesOnAfterALimitIsToldAtItsEndWithAllItsTime(t *testing.T) {
	for name, tc := range map[string]struct {
		first, second time.Duration
		looks         bool
		want          []string
	}{
		"long then short":                  {longEnough, time.Minute, true, []string{"conversation_finished finished"}},
		"long together":                    {2 * time.Minute, 2 * time.Minute, true, []string{"conversation_finished finished"}},
		"short together":                   {time.Minute, time.Minute, true, nil},
		"resumed before the server looked": {longEnough, time.Minute, false, []string{"conversation_finished finished"}},
	} {
		t.Run(name, func(t *testing.T) {
			a, w, _ := limitEnv(t)
			e := turnEnvOf(a)
			sub := e.send(e.owner)
			if err := e.svc.WaitForLimit(t.Context(), w); err != nil {
				t.Fatal(err)
			}
			e.clock.advance(tc.first)
			e.end(turnLimited, tc.first, sub)
			if tc.looks {
				e.look()
				e.look()
			}
			e.want()
			e.clock.advance(2 * time.Hour)
			e.sch.RunDue(t.Context())
			if e.rows() != 1 {
				t.Fatalf("%d replies went on", e.rows())
			}
			e.look()
			e.want()
			e.clock.advance(tc.second)
			e.end(turnDone, tc.second, 3001)
			e.look()
			e.look()
			e.want(tc.want...)
		})
	}
}

func TestAContinuedAnswerIsToldByItsOwnLength(t *testing.T) {
	for ran, want := range map[time.Duration][]string{time.Minute: nil, longEnough: {"conversation_finished finished"}} {
		e := newTurnEnv(t)
		e.end(turnFailed, time.Minute, e.send(e.owner))
		e.look()
		if got := e.continueOnBackup(); got.code != http.StatusAccepted {
			t.Fatalf("continue answered %d %s", got.code, got.body)
		}
		e.end(turnDone, ran, 3001)
		e.look()
		e.want(want...)
	}
}

func TestAChatPutAwayTellsNothingAlsoOnceItIsBack(t *testing.T) {
	for column, away := range map[string]string{"archived_at": "'now'", "trashed_at": "1"} {
		for _, before := range []bool{false, true} {
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			e.handOver()
			var run int64
			if before {
				run = e.end(turnDone, longEnough, sub)
				e.look()
				e.want("conversation_browser")
			}
			e.exec(`UPDATE conversations SET ` + column + ` = ` + away)
			if !before {
				run = e.end(turnDone, longEnough, sub)
				e.look()
				e.want()
			}
			for range 2 {
				if e.waiting() != 0 || e.stands(run) {
					t.Fatalf("%s, ended before %v: the hand-over waits", column, before)
				}
				e.exec(`UPDATE conversations SET ` + column + ` = NULL`)
				e.look()
			}
		}
	}
}

func TestAnAnsweredHandOverStaysAnswered(t *testing.T) {
	e := newTurnEnv(t)
	sub := e.send(e.owner)
	e.handOver()
	run := e.end(turnDone, time.Second, sub)
	e.look()
	next := e.send(e.owner)
	e.look()
	e.end(turnDone, time.Second, next)
	for _, later := range []time.Duration{time.Second, 8 * 24 * time.Hour, turnNoticeKeep} {
		e.clock.advance(later)
		if err := e.svc.sweepTurnNotices(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.watchRuns(t.Context(), e.db, e.c.ID); err != nil {
			t.Fatal(err)
		}
		e.look()
		if e.waiting() != 0 || e.stands(run) {
			t.Fatal("an answered hand-over waits again")
		}
	}
	e.want("conversation_browser")
	if n := e.count("SELECT count(*) FROM conversation_run_notices"); n != 0 {
		t.Fatalf("%d old records are left", n)
	}
}

func TestAClosedRunCannotBeOpenedAgain(t *testing.T) {
	e := newTurnEnv(t)
	e.end(turnDone, time.Second, e.send(e.owner))
	e.look()
	if _, err := e.db.Exec("UPDATE conversation_run_notices SET closed_at = NULL"); err == nil {
		t.Fatal("a closed run was opened again")
	}
}

func TestWhetherATurnStandsIsAskedOfTheRuntime(t *testing.T) {
	e := newTurnEnv(t)
	run := e.end(turnDone, longEnough, e.send(e.owner))
	e.look()
	ref := notifications.Ref{Conversation: e.c.ID, ConversationRuntime: e.agent, Run: run}
	guest := e.invite(e.owner, e.ws, "guest@example.com")
	if ok, err := e.svc.TurnStandsNow(t.Context(), guest.id, ref); ok || err != nil {
		t.Fatalf("somebody else's turn stands: %v, %v", ok, err)
	}
	e.turns.runsErr = errors.New("down")
	if ok, err := e.svc.TurnStandsNow(t.Context(), e.owner.id, ref); ok || err == nil {
		t.Fatalf("a runtime that can't be asked gave %v, %v", ok, err)
	}
	e.turns.runsErr = &agentrt.StatusError{Code: http.StatusNotFound}
	if e.stands(run) {
		t.Fatal("a chat the runtime lost still stands")
	}
	e.turns.runsErr = nil
	if !e.stands(run) {
		t.Fatal("the turn is no longer news")
	}
	e.turns.onRead = func() { e.front(e.clock.now(), false) }
	if e.stands(run) {
		t.Fatal("a chat that came to the front while the runtime was asked still stands")
	}
}

func TestTheLookReadsOnlyWatchedChats(t *testing.T) {
	e := newTurnEnv(t)
	var id, parent, unused int
	var detail string
	if err := e.db.QueryRow(`EXPLAIN QUERY PLAN SELECT conversation_id FROM conversation_run_state w WHERE w.watched = 1 ORDER BY w.conversation_id`).Scan(&id, &parent, &unused, &detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "conversation_run_state_watched") {
		t.Fatalf("the look reads %q", detail)
	}
}

func TestAMessageSentBeforeTheHandOverIsNoAnswerToIt(t *testing.T) {
	e := newTurnEnv(t)
	sub := e.send(e.owner)
	queued := e.send(e.owner)
	e.handOver()
	run := e.end(turnDone, time.Second, sub)
	e.look()
	e.want("conversation_browser")
	if e.waiting() != 1 || !e.stands(run) {
		t.Fatal("a message from before the hand-over answered it")
	}
	e.end(turnDone, time.Second, queued)
	e.look()
	if e.waiting() != 1 {
		t.Fatal("the hand-over ended without an answer")
	}
	e.send(e.owner)
	e.look()
	if e.waiting() != 0 || e.stands(run) {
		t.Fatal("the hand-over still waits after an answer")
	}
}

func TestALimitedReplyIsToldWholeHoweverLateTheLookIs(t *testing.T) {
	for _, browser := range []bool{false, true} {
		a, w, _ := limitEnv(t)
		e := turnEnvOf(a)
		sub := e.send(e.owner)
		want := "conversation_finished finished"
		if browser {
			e.handOver()
			want = "conversation_browser"
		}
		if err := e.svc.WaitForLimit(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		e.clock.advance(longEnough)
		e.end(turnLimited, longEnough, sub)
		e.clock.advance(2 * time.Hour)
		e.sch.RunDue(t.Context())
		e.clock.advance(time.Minute)
		run := e.end(turnDone, time.Minute, 3001)
		e.exec("DELETE FROM continue_attempts")
		e.exec("DELETE FROM scheduled_jobs")
		e.look()
		e.want(want)
		if !e.stands(run) || browser != (e.waiting() == 1) {
			t.Fatal("the notice of the whole reply doesn't stand")
		}
	}
}

func TestALimitThatAnotherRunFollowedIsToldAsItsOwnEnd(t *testing.T) {
	e := newTurnEnv(t)
	first, second := e.send(e.owner), e.send(e.owner)
	e.end(turnLimited, longEnough, first)
	e.end(turnLimited, time.Second, second)
	e.turns.accept(3001, agentrt.RunMessage{Continued: true, Automatic: true})
	e.end(turnDone, time.Second, 3001)
	e.look()
	e.want("conversation_finished failed")
}

func TestAChatPutAwayAndBackBetweenTwoLooksHasNothingLeft(t *testing.T) {
	for column, away := range map[string]string{"archived_at": "'now'", "trashed_at": "1"} {
		for name, tc := range map[string]struct {
			endsAfter time.Duration
			ran       time.Duration
			want      []string
		}{
			"ended before":                       {-time.Minute, longEnough, nil},
			"went on, handed over":               {time.Minute, longEnough, []string{"conversation_finished finished"}},
			"started after, handed over":         {time.Hour, time.Minute, []string{"conversation_browser"}},
			"short, went on, had handed it over": {time.Minute, 2 * time.Minute, nil},
		} {
			e := newTurnEnv(t)
			sub := e.send(e.owner)
			e.handOver()
			e.exec(`UPDATE conversations SET ` + column + ` = ` + away)
			e.exec(`UPDATE conversations SET ` + column + ` = NULL`)
			e.exec(`UPDATE conversation_run_state SET since = 0`)
			ended := time.Now().Add(tc.endsAfter).UnixMilli()
			state := turnDone
			state.StartedAt, state.EndedAt = ended-tc.ran.Milliseconds(), ended
			e.turns.end(state, sub)
			e.look()
			if got := e.told(); strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("%s, %s: told %q, want %q", column, name, got, tc.want)
			}
			if waits := name == "started after, handed over"; waits != (e.waiting() == 1) {
				t.Fatalf("%s, %s: %d hand-overs wait", column, name, e.waiting())
			}
		}
	}
}

func TestAChatPutAwayDuringALimitEndsTheHandOverBeforeIt(t *testing.T) {
	for _, tc := range []struct{ looked, away bool }{{}, {looked: true}, {away: true}, {true, true}} {
		e := newTurnEnv(t)
		sub := e.send(e.owner)
		e.exec(`UPDATE conversation_run_state SET since = 0`)
		e.handOver()
		limited, resumed := turnLimited, turnDone
		limited.EndedAt = time.Now().Add(-time.Minute).UnixMilli()
		limited.StartedAt = limited.EndedAt - 1000
		resumed.StartedAt = time.Now().Add(time.Minute).UnixMilli()
		resumed.EndedAt = resumed.StartedAt + 1000
		e.turns.end(limited, sub)
		e.turns.accept(3001, agentrt.RunMessage{Continued: true, Automatic: true})
		if tc.looked {
			e.look()
			e.want()
		}
		if tc.away {
			e.exec(`UPDATE conversations SET archived_at = 'now'`)
			e.exec(`UPDATE conversations SET archived_at = NULL`)
		}
		e.turns.end(resumed, 3001)
		e.look()
		if tc.away {
			e.want()
		} else {
			e.want("conversation_browser")
		}
	}
}

func TestAnyRequestIDOfTheOwnersIsTheirOwnMessage(t *testing.T) {
	for _, request := range []string{"origin:work", "origin:routine-run:41", "limit:1"} {
		e := newTurnEnv(t)
		e.end(turnDone, longEnough, e.sendAs(e.owner, request))
		e.look()
		e.want("conversation_finished finished")
	}
}

func TestAMessageLeftInTheQueueDoesNotKeepTheChatWatched(t *testing.T) {
	e := newTurnEnv(t)
	guest := e.invite(e.owner, e.ws, "guest@example.com")
	e.owner.expect(http.StatusOK, "PUT", path(e.ws, fmt.Sprintf("/%d/members/%d", e.c.ID, guest.id)), map[string]string{"role": RoleParticipant})
	sub, left := e.send(e.owner), e.send(e.owner)
	e.clock.advance(time.Hour)
	e.end(turnFailed, longEnough, sub)
	e.turns.queued = map[int64]bool{e.turns.members[left]: true}
	e.look()
	e.want("conversation_finished failed")
	if e.watched() != 0 {
		t.Fatal("a chat where nothing runs is still watched")
	}
	theirs := e.sendAs(guest, "guests")
	if e.watched() != 1 {
		t.Fatal("the message that starts the queue again doesn't have the chat watched")
	}
	e.end(turnDone, longEnough, left, theirs)
	e.look()
	e.want("conversation_finished failed", "conversation_finished finished")
}
