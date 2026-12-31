package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

func (e *env) resumed(c Conversation) int {
	e.t.Helper()
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return e.rt.resumes[c.agentIDForTest(e.t, e)]
}

func (e *env) continueBody(provider, model string, after int64) map[string]any {
	return map[string]any{"model": map[string]any{"provider": provider, "model_id": model}, "after_entry": after}
}

func (e *env) continues() []continueCall {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return append([]continueCall(nil), e.rt.resumed...)
}

func TestOwnerContinuesAConversation(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	got := decode[SubmissionReply](t, owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7)))
	if got.SubmissionID == 0 || e.resumed(c) != 1 {
		t.Fatalf("continue = %+v, resumed %d times; want a submission and one call", got, e.resumed(c))
	}
	e.rt.mu.Lock()
	inputs := len(e.rt.inputs)
	e.rt.mu.Unlock()
	if inputs != 0 {
		t.Fatalf("a continue sent %d inputs, want none", inputs)
	}
}

func TestAnotherUserCannotContinueAConversation(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	outsider := e.invite(owner, ws, "outsider@example.com")
	other := e.workspace(owner, outsider)
	c := owner.create(ws, nil)
	url := fmt.Sprintf("/%d/continue", c.ID)
	member.expect(http.StatusNotFound, http.MethodPost, path(ws, url), e.continueBody("script", "script-1", 7))
	owner.expect(http.StatusNotFound, http.MethodPost, path(other, url), e.continueBody("script", "script-1", 7))
	outsider.expect(http.StatusNotFound, http.MethodPost, path(other, url), e.continueBody("script", "script-1", 7))
	owner.expect(http.StatusNotFound, http.MethodPost, path(ws, "/999999/continue"), e.continueBody("script", "script-1", 7))
	owner.expect(http.StatusNotFound, http.MethodPost, path(ws, "/x/continue"), e.continueBody("script", "script-1", 7))
	if got := e.resumed(c); got != 0 {
		t.Fatalf("the agent runtime was asked to continue %d times, want none", got)
	}
}

func TestContinueIsRefusedForAnArchivedConversation(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	e.svc.agent = func(context.Context) (Runtime, error) {
		t.Error("the agent runtime was reached for an archived conversation")
		return e.rt, nil
	}
	rec := owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if code := decode[map[string]string](t, rec)["code"]; code != string(apierr.CodeConversationArchived) {
		t.Fatalf("code = %q", code)
	}
	if got := e.resumed(c); got != 0 {
		t.Fatalf("an archived conversation was continued %d times", got)
	}
}

func TestContinueOfABusyConversationIsRefused(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.err = &agentrt.StatusError{Code: 409, Message: "the conversation is busy", Reason: "busy"}
	e.rt.mu.Unlock()
	rec := owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if code := decode[map[string]string](t, rec)["code"]; code != string(apierr.CodeConversationBusy) {
		t.Fatalf("code = %q, want %q", code, apierr.CodeConversationBusy)
	}
}

func TestContinueRechecksTheArchiveBeforeTheCall(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.svc.agent = func(context.Context) (Runtime, error) {
		if _, err := e.db.Exec(`UPDATE conversations SET archived_at = 'now' WHERE id = ?`, c.ID); err != nil {
			t.Error(err)
		}
		return e.rt, nil
	}
	owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if got := e.resumed(c); got != 0 {
		t.Fatalf("the agent runtime was asked to continue %d times after the archive, want none", got)
	}
}

func TestContinueOfALostConversationIsGone(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.err = &agentrt.StatusError{Code: 404, Message: "unknown conversation"}
	e.rt.mu.Unlock()
	owner.expect(http.StatusGone, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
}

func TestContinueRunsOnTheModelItWasGiven(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 9))
	got := e.continues()
	want := continueCall{model: agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}, after: 9}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("the runtime was asked %+v, want [%+v]", got, want)
	}
	e.rt.mu.Lock()
	sets := e.rt.sets
	e.rt.mu.Unlock()
	if sets != 0 {
		t.Fatalf("the continue wrote the conversation's model on its own: %d model writes", sets)
	}
}

func TestContinueNeedsAModelAndTheEntryItAnswers(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	url := path(ws, fmt.Sprintf("/%d/continue", c.ID))
	owner.expect(http.StatusBadRequest, http.MethodPost, url, map[string]any{})
	owner.expect(http.StatusBadRequest, http.MethodPost, url, e.continueBody("script", "script-1", 0))
	owner.expect(http.StatusBadRequest, http.MethodPost, url, map[string]any{"after_entry": 3})
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("the runtime was asked to continue after refused requests: %+v", got)
	}
}

func TestContinueOfAStaleFailureIsRefused(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.err = &agentrt.StatusError{Code: 409, Message: "the conversation moved on", Reason: "moved"}
	e.rt.mu.Unlock()
	rec := owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if code := decode[map[string]string](t, rec)["code"]; code != string(apierr.CodeConversationMoved) {
		t.Fatalf("code = %q, want %q", code, apierr.CodeConversationMoved)
	}
}

func TestContinueBehindAQueuedMessageIsRefusedWithItsOwnCode(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.err = &agentrt.StatusError{Code: 409, Message: "messages are queued behind the failed reply", Reason: "queued"}
	e.rt.mu.Unlock()
	rec := owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if code := decode[map[string]string](t, rec)["code"]; code != string(apierr.CodeConversationQueued) {
		t.Fatalf("code = %q, want %q", code, apierr.CodeConversationQueued)
	}
}

func TestContinueOnAModelTheOwnerCannotRunIsRefusedBeforeTheRuntime(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	url := path(ws, fmt.Sprintf("/%d/continue", c.ID))
	e.runnable = e.runnable[:1]
	rec := owner.expect(http.StatusConflict, http.MethodPost, url, e.continueBody("backup", "b-1", 7))
	if code := decode[map[string]string](t, rec)["code"]; code != string(apierr.CodeModelUnavailable) {
		t.Fatalf("code = %q, want %q", code, apierr.CodeModelUnavailable)
	}
	owner.expect(http.StatusConflict, http.MethodPost, url, e.continueBody("script", "no-such-model", 7))
	owner.expect(http.StatusBadRequest, http.MethodPost, url, e.continueBody("u999-mine", "m", 7))
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("the runtime was asked to continue on a model that can't be run: %+v", got)
	}
}

func TestContinueModelsAreThoseTheOwnerCanRunWhenListedAndWhenContinuing(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	listing := path(ws, fmt.Sprintf("/%d/continue-models", c.ID))
	names := func() []string {
		var out []string
		for _, p := range decode[ContinueModels](t, owner.expect(http.StatusOK, http.MethodGet, listing, nil)).Providers {
			out = append(out, p.Provider)
		}
		return out
	}
	if got := names(); len(got) != 2 {
		t.Fatalf("listed %v, want both providers", got)
	}
	e.runnable = []providers.Choice{e.runnable[0]}
	if got := names(); len(got) != 1 || got[0] != "script" {
		t.Fatalf("listed %v after the other became unusable, want [script]", got)
	}
	owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
}

func TestContinueTakesAModelTheEndpointListsButTheAccountDoesNotOffer(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	cont := path(ws, fmt.Sprintf("/%d/continue", c.ID))
	owner.expect(http.StatusConflict, http.MethodPost, cont, e.continueBody("backup", "b-listed", 7))
	e.runnable[1].Listed = []providers.ModelChoice{{ID: "b-listed", Name: "B listed"}}
	owner.expect(http.StatusAccepted, http.MethodPost, cont, e.continueBody("backup", "b-listed", 7))
	if got := e.continues(); len(got) != 1 || got[0].model.ModelID != "b-listed" {
		t.Fatalf("continued with %+v", got)
	}
}

func TestAnotherUserCannotListAConversationsContinueModels(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	c := owner.create(ws, nil)
	member.expect(http.StatusNotFound, http.MethodGet, path(ws, fmt.Sprintf("/%d/continue-models", c.ID)), nil)
	owner.expect(http.StatusNotFound, http.MethodGet, path(ws, "/999999/continue-models"), nil)
}

func TestContinueRechecksTheArchiveAfterLookingUpTheModels(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.svc.SetContinueModels(func(context.Context, Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		if _, err := e.db.Exec(`UPDATE conversations SET archived_at = 'now' WHERE id = ?`, c.ID); err != nil {
			t.Error(err)
		}
		return e.runnable, nil
	})
	owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("the runtime was asked to continue an archived conversation: %+v", got)
	}
}

func TestAContinuedRunIsCountedInUsage(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	clearUsageMark(t, e, c.ID)
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	var marked bool
	if err := e.db.QueryRow(`SELECT usage_mark IS NOT NULL FROM conversations WHERE id = ?`, c.ID).Scan(&marked); err != nil {
		t.Fatal(err)
	}
	if !marked {
		t.Fatal("a continue left the conversation without a usage mark, so its run's tokens are never counted")
	}
}

func TestContinueRechecksTheArchiveAfterTheUsageLookup(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	clearUsageMark(t, e, c.ID)
	e.rt.onEntries = func() {
		if _, err := e.db.Exec(`UPDATE conversations SET archived_at = 'now' WHERE id = ?`, c.ID); err != nil {
			t.Error(err)
		}
	}
	owner.expect(http.StatusConflict, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("the runtime was asked to continue an archive that came during the usage lookup: %+v", got)
	}
}

func TestAnArchiveWaitsForAContinueThatPassedItsCheck(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	archived := make(chan struct{})
	e.rt.setOnContinue(func() {
		go func() {
			owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
			close(archived)
		}()
		select {
		case <-archived:
			t.Error("an archive finished while a continue that had passed its archive check was still being admitted")
		case <-time.After(300 * time.Millisecond):
		}
	})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	waitFor(t, "the archive to finish after the continue", func() bool {
		select {
		case <-archived:
			return true
		default:
			return false
		}
	})
}

func TestContinueAsksForTheModelsOfTheConversationItContinues(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	var asked []Principal
	var mu sync.Mutex
	e.svc.SetContinueModels(func(_ context.Context, p Principal, _ func(providers.Choice) bool) ([]providers.Choice, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, p)
		return e.runnable, nil
	})
	owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d/continue-models", c.ID)), nil)
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7))
	want := Principal{Conversation: c.ID, AgentConversation: c.agentIDForTest(t, e), Workspace: ws, User: owner.id}
	if len(asked) != 2 || asked[0] != want || asked[1] != want {
		t.Fatalf("the models were asked for %+v, want the conversation %+v each time", asked, want)
	}
}

func TestAContinuedRunIsCountedInTheDailyUsageWhenItSettles(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	clearUsageMark(t, e, c.ID)
	e.rt.rawEntries = map[int64][]json.RawMessage{agent: {json.RawMessage(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":"hi"}]}`)}}
	e.rt.settle = make(chan struct{})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 1))
	e.rt.mu.Lock()
	e.rt.rawEntries[agent] = append(e.rt.rawEntries[agent], usageEntries(2, 2)...)
	e.rt.mu.Unlock()
	close(e.rt.settle)
	waitFor(t, "the continued reply's tokens to be counted", func() bool {
		input, output, _ := agentUsage(t, e, owner.id)
		return input == 3 && output == 2
	})
}

func TestTheReplyOfAContinueNamesTheModelTheRuntimeAdmittedItOn(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	admitted := agentrt.ModelRef{Provider: "backup", ModelID: "b-2"}
	e.rt.mu.Lock()
	e.rt.admitsOn = &admitted
	e.rt.mu.Unlock()
	got := decode[SubmissionReply](t, owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7)))
	if got.Model != (modelRef{Provider: "backup", ModelID: "b-2"}) {
		t.Fatalf("the reply names %+v, want the model the run was admitted on, not the one that was sent", got.Model)
	}
}

func (c *client) sendCancelled(ctx context.Context, method, path string, body any) <-chan *httptest.ResponseRecorder {
	c.e.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		c.e.t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	done := make(chan *httptest.ResponseRecorder, 1)
	rec := httptest.NewRecorder()
	go func() {
		c.e.h.ServeHTTP(rec, r)
		done <- rec
	}()
	return done
}

func TestACancelledRequestStopsWaitingForTheAdmissionLock(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	unlock, ok := e.svc.lock(context.Background(), c.ID)
	if !ok {
		t.Fatal("the lock of a free conversation was refused")
	}
	requests := map[string]struct {
		method, path string
		body         any
	}{
		"an archive": {http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true}},
		"a continue": {http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("script", "script-1", 7)},
	}
	for name, q := range requests {
		ctx, cancel := context.WithCancel(context.Background())
		done := owner.sendCancelled(ctx, q.method, q.path, q.body)
		select {
		case <-done:
			t.Fatalf("%s finished while the lock was held", name)
		case <-time.After(200 * time.Millisecond):
		}
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s kept waiting for the lock after its request was cancelled", name)
		}
	}
	unlock()
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("a cancelled continue reached the runtime: %+v", got)
	}
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	e.svc.mu.Lock()
	left := len(e.svc.guards)
	e.svc.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d conversation locks are left after every waiter went", left)
	}
}

func (e *env) holdsOnModel(id int64, users int) bool {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	h := e.svc.modelHolds[id]
	return h != nil && h.users == users
}

func TestAContinueCannotPassAMentionBetweenItsSwitchAndItsSend(t *testing.T) {
	e := newEnv(t, false)
	e.svc.modelWait = 50 * time.Millisecond
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	mentioned := agentrt.ModelRef{Provider: "cli-codex", ModelID: "default"}

	submitting, release := make(chan struct{}), make(chan struct{})
	e.rt.mu.Lock()
	e.rt.onSubmit = func() {
		close(submitting)
		<-release
	}
	e.rt.mu.Unlock()

	sent := make(chan int, 1)
	go func() {
		sent <- owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention(mentioned.Provider, mentioned.ModelID, "hello")).Code
	}()
	select {
	case <-submitting:
	case code := <-sent:
		t.Fatalf("the mention answered %d before it reached the runtime", code)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the mention never reached the runtime")
	}

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	if rec.Code != http.StatusConflict || apiErrorCode(t, rec.Body.Bytes()) != string(apierr.CodeConversationBusy) {
		close(release)
		t.Fatalf("a continue during a mention's switch and send answered %d %s, want 409 conversation_busy", rec.Code, rec.Body.String())
	}
	e.rt.mu.Lock()
	reached := e.rt.continueCalls
	e.rt.mu.Unlock()
	if got := e.continues(); len(got) != 0 || reached != 0 {
		close(release)
		t.Fatalf("the runtime was asked to continue between a mention's switch and send: %+v, %d calls", got, reached)
	}
	close(release)
	if code := <-sent; code != http.StatusAccepted {
		t.Fatalf("the mention answered %d, want 202", code)
	}
	e.rt.mu.Lock()
	got := e.rt.models[agent]
	e.rt.mu.Unlock()
	if got != mentioned {
		t.Fatalf("the model is %+v after the mention, want the one it named, %+v", got, mentioned)
	}
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
}

func TestAMentionWaitsForAContinueBeingAdmitted(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)

	admitting, release := make(chan struct{}), make(chan struct{})
	e.rt.setOnContinue(func() {
		close(admitting)
		<-release
	})
	continued := make(chan int, 1)
	go func() {
		continued <- owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7)).Code
	}()
	select {
	case <-admitting:
	case code := <-continued:
		t.Fatalf("the continue answered %d before it reached the runtime", code)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the continue never reached the runtime")
	}

	sent := make(chan int, 1)
	go func() {
		sent <- owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention("cli-codex", "default", "hello")).Code
	}()
	for waiting := false; !waiting; {
		select {
		case code := <-sent:
			close(release)
			t.Fatalf("a mention answered %d while a continue was being admitted", code)
		default:
			waiting = e.holdsOnModel(c.ID, 2)
			runtime.Gosched()
		}
	}
	e.rt.mu.Lock()
	switched := e.rt.sets
	e.rt.mu.Unlock()
	if switched != 0 {
		close(release)
		t.Fatalf("a mention switched the model %d times while a continue was being admitted", switched)
	}
	close(release)
	if code := <-continued; code != http.StatusAccepted {
		t.Fatalf("the continue answered %d, want 202", code)
	}
	if code := <-sent; code != http.StatusAccepted {
		t.Fatalf("the mention answered %d, want 202", code)
	}
}

func TestAStalledContinueEndsAtItsDeadlineAndFreesTheHold(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit, e.svc.admitMargin = 50*time.Millisecond, time.Millisecond
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.stallContinue = true

	done := make(chan int, 1)
	go func() {
		done <- owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7)).Code
	}()
	select {
	case code := <-done:
		if code != http.StatusServiceUnavailable {
			t.Fatalf("the stalled continue answered %d, want 503", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stalled continue never ended")
	}
	for end := time.Now().Add(2 * time.Second); e.holdsOnModel(c.ID, 1) && time.Now().Before(end); {
		runtime.Gosched()
	}
	e.svc.mu.Lock()
	holds := len(e.svc.modelHolds)
	e.svc.mu.Unlock()
	if holds != 0 {
		t.Fatalf("%d model holds are left after the stalled continue ended", holds)
	}
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), map[string]any{"provider": "backup", "model_id": "b-1"})
}

func (e *env) modelOf(c Conversation) agentrt.ModelRef {
	e.t.Helper()
	agent := c.agentIDForTest(e.t, e)
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return e.rt.models[agent]
}

func (e *env) otherWriterSetsModel(c Conversation, model agentrt.ModelRef) func() {
	agent := c.agentIDForTest(e.t, e)
	return func() {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		e.rt.write(agent, model)
	}
}

func TestAContinueThatLandsAfterAMentionCannotChangeTheModel(t *testing.T) {
	for name, mentioned := range map[string]agentrt.ModelRef{
		"another model":          {Provider: "cli-codex", ModelID: "default"},
		"the model already used": defaultModel,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			e.admissionEndsAfterTheRuntimeReturns()
			owner, ws := e.setup()
			c := owner.create(ws, nil)
			e.rt.mu.Lock()
			e.rt.lateContinue = true
			e.rt.mu.Unlock()

			rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("the stalled continue answered %d, want 503", rec.Code)
			}
			rec = owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention(mentioned.Provider, mentioned.ModelID, "hello"))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("the mention answered %d, want 202", rec.Code)
			}
			err := e.rt.landLate()
			var refused *agentrt.StatusError
			if !errors.As(err, &refused) || refused.Reason != "model_changed" {
				t.Fatalf("the continue that stalled landed with %v, want a refusal because the model changed", err)
			}
			if got := e.modelOf(c); got != mentioned {
				t.Fatalf("the model is %+v after the late continue, want the mention's %+v", got, mentioned)
			}
			if got := e.continues(); len(got) != 0 {
				t.Fatalf("a continue that stalled was admitted after a mention: %+v", got)
			}
		})
	}
}

func TestAnAnswerOf503MeansNothingIsAdmittedAfterItNotEvenAfterAnArchive(t *testing.T) {
	e := newEnv(t, false)
	e.admissionEndsAfterTheRuntimeReturns()
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.lateContinue = true
	e.rt.enforceAdmitBy = true
	e.rt.mu.Unlock()

	started := time.Now()
	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	answered := time.Now()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("the stalled continue answered %d, want 503", rec.Code)
	}
	if took, least := answered.Sub(started), e.svc.admitLimit+e.svc.admitMargin; took < least {
		t.Fatalf("the 503 came after %v, before the admit-by time and its margin (%v) had passed: the runtime could still admit the turn", took, least)
	}
	e.mustHaveWaitedOutTheAdmission(answered)
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	err := e.rt.landLate()
	var refused *agentrt.StatusError
	if !errors.As(err, &refused) || refused.Reason != "too_late" {
		t.Fatalf("the continue that stalled landed with %v after the 503 and an archive, want a refusal because its time had passed", err)
	}
	if got := e.continues(); len(got) != 0 {
		t.Fatalf("a continue was admitted after the 503 and the archive: %+v", got)
	}
}

func TestEverySubmissionAndContinueCarriesTheTimeItMustBeAdmittedBy(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit = time.Minute
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	before := time.Now()
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention("cli-codex", "default", "hi"))
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	if len(e.rt.deadlines) != 3 {
		t.Fatalf("the runtime saw %d requests that admit a turn, want 3", len(e.rt.deadlines))
	}
	for i, by := range e.rt.deadlines {
		if by.Before(before.Add(time.Minute)) || by.After(time.Now().Add(time.Minute)) {
			t.Errorf("request %d carried the admit-by time %v, want a minute from when it was handled", i, by)
		}
	}
}

func TestASendWhoseOutcomeIsUnknownIsAnsweredOnlyAfterItsAdmitByTimeAndMargin(t *testing.T) {
	e := newEnv(t, false)
	e.admissionEndsAfterTheRuntimeReturns()
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.submitErr = errors.New("connection reset")
	e.rt.mu.Unlock()

	started := time.Now()
	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a send that got no answer was answered %d, want 503", rec.Code)
	}
	if took, least := time.Since(started), e.svc.admitLimit+e.svc.admitMargin; took < least {
		t.Fatalf("the 503 came after %v, before the admit-by time and its margin (%v) had passed", took, least)
	}
}

func TestAnUnclearAnswerWaitsForTheMarginAfterTheAdmitByTime(t *testing.T) {
	lost := errors.New("connection reset")
	for name, lose := range map[string]func(e *env, owner *client, ws int64, c Conversation) int{
		"send": func(e *env, owner *client, ws int64, c Conversation) int {
			e.rt.submitErr = lost
			return owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"}).Code
		},
		"continue": func(e *env, owner *client, ws int64, c Conversation) int {
			e.rt.continueErr = lost
			return owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7)).Code
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, false)
				e.svc.admitMargin = 5 * time.Second
				owner, ws := e.setup()
				c := owner.create(ws, nil)
				if code := lose(e, owner, ws, c); code != http.StatusServiceUnavailable {
					t.Fatalf("a %s that got no answer was answered %d, want 503", name, code)
				}
				e.mustHaveWaitedOutTheAdmission(time.Now())
			})
		})
	}
}

func TestASendTheRuntimeRefusedIsAnsweredAtOnce(t *testing.T) {
	e := newEnv(t, false)
	e.svc.admitLimit = time.Minute
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.onSubmit = e.otherWriterSetsModel(c, agentrt.ModelRef{Provider: "backup", ModelID: "b-1"})
	e.rt.mu.Unlock()
	started := time.Now()
	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	if rec.Code != http.StatusConflict || time.Since(started) > 10*time.Second {
		t.Fatalf("a send the runtime refused answered %d after %v, want 409 at once", rec.Code, time.Since(started))
	}
}

func TestAMentionIsRefusedWhenAContinueChangedTheModelBeforeItsSend(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	continued := agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}
	e.rt.mu.Lock()
	e.rt.onSubmit = e.otherWriterSetsModel(c, continued)
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention("cli-codex", "default", "hello"))
	if rec.Code != http.StatusConflict || apiErrorCode(t, rec.Body.Bytes()) != string(apierr.CodeConversationBusy) {
		t.Fatalf("a mention whose model was changed by another request answered %d %s, want 409 conversation_busy", rec.Code, rec.Body.String())
	}
	if got := e.modelOf(c); got != continued {
		t.Fatalf("the model is %+v, want the other request's %+v left alone", got, continued)
	}
	e.rt.mu.Lock()
	inputs := len(e.rt.inputs)
	e.rt.mu.Unlock()
	if inputs != 0 {
		t.Fatalf("a mention was admitted on a model it did not switch to: %d inputs", inputs)
	}
}

func TestAMessageIsRefusedWhenTheModelChangedAfterItWasRead(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.onSubmit = e.otherWriterSetsModel(c, agentrt.ModelRef{Provider: "backup", ModelID: "b-1"})
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
	if rec.Code != http.StatusConflict || apiErrorCode(t, rec.Body.Bytes()) != string(apierr.CodeConversationBusy) {
		t.Fatalf("a message whose model changed answered %d %s, want 409 conversation_busy", rec.Code, rec.Body.String())
	}
}

func TestAContinueIsRefusedWhenTheModelChangedAfterItWasRead(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	other := agentrt.ModelRef{Provider: "cli-codex", ModelID: "default"}
	e.rt.mu.Lock()
	e.rt.setOnContinue(e.otherWriterSetsModel(c, other))
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	if rec.Code != http.StatusConflict || apiErrorCode(t, rec.Body.Bytes()) != string(apierr.CodeConversationBusy) {
		t.Fatalf("a continue whose model changed answered %d %s, want 409 conversation_busy", rec.Code, rec.Body.String())
	}
	if got := e.modelOf(c); got != other {
		t.Fatalf("the model is %+v, want the other request's %+v left alone", got, other)
	}
}

func TestAModelChangeIsRefusedWhenTheModelChangedAfterItWasRead(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	other := agentrt.ModelRef{Provider: "cli-codex", ModelID: "default"}
	e.rt.mu.Lock()
	e.rt.onSetModel = e.otherWriterSetsModel(c, other)
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), map[string]any{"provider": "backup", "model_id": "b-1"})
	if rec.Code != http.StatusConflict || apiErrorCode(t, rec.Body.Bytes()) != string(apierr.CodeConversationBusy) {
		t.Fatalf("a model change whose model changed answered %d %s, want 409 conversation_busy", rec.Code, rec.Body.String())
	}
	if got := e.modelOf(c); got != other {
		t.Fatalf("the model is %+v, want the other request's %+v left alone", got, other)
	}
}

func TestAContinueThatCouldNotReachTheRuntimeIsNotRetriedAfterAnArchive(t *testing.T) {
	e := newEnv(t, false)
	e.admissionEndsAfterTheRuntimeReturns()
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.mu.Lock()
	e.rt.continueErr = errors.New("connection reset")
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/continue", c.ID)), e.continueBody("backup", "b-1", 7))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a continue that could not reach the runtime answered %d, want 503", rec.Code)
	}
	e.svc.mu.Lock()
	holds := len(e.svc.modelHolds)
	e.svc.mu.Unlock()
	if holds != 0 {
		t.Fatalf("%d model holds are left once the continue answered: something is still working for it", holds)
	}
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	e.rt.mu.Lock()
	e.rt.continueErr = nil
	calls := e.rt.continueCalls
	e.rt.mu.Unlock()
	if calls != 1 || len(e.continues()) != 0 {
		t.Fatalf("the runtime saw %d continue calls and admitted %+v: nothing may be admitted for a continue that was answered, least of all after an archive", calls, e.continues())
	}
}

func TestAMentionIsRefusedWhenAContinueChangedTheModelBeforeItsSwitch(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	continued := agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}
	e.rt.mu.Lock()
	e.rt.onSetModel = e.otherWriterSetsModel(c, continued)
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention("cli-codex", "default", "hello"))
	if rec.Code != http.StatusConflict || apiErrorCode(t, rec.Body.Bytes()) != string(apierr.CodeConversationBusy) {
		t.Fatalf("a mention whose switch found another model answered %d %s, want 409 conversation_busy", rec.Code, rec.Body.String())
	}
	if got := e.modelOf(c); got != continued {
		t.Fatalf("the model is %+v, want the other request's %+v left alone", got, continued)
	}
	e.rt.mu.Lock()
	inputs := len(e.rt.inputs)
	e.rt.mu.Unlock()
	if inputs != 0 {
		t.Fatalf("a mention was admitted after its switch was refused: %d inputs", inputs)
	}
}

func TestAMentionThatFailsDoesNotPutTheModelBackOverAnotherRequest(t *testing.T) {
	e := newEnv(t, false)
	e.admissionEndsAfterTheRuntimeReturns()
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	continued := agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}
	e.rt.mu.Lock()
	e.rt.onSubmit = e.otherWriterSetsModel(c, continued)
	e.rt.submitErr = errors.New("connection reset")
	e.rt.mu.Unlock()

	rec := owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), mention("cli-codex", "default", "hello"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a mention that could not be sent answered %d, want 503", rec.Code)
	}
	if got := e.modelOf(c); got != continued {
		t.Fatalf("the model is %+v, want the other request's %+v: the put-back overwrote it", got, continued)
	}
}

func TestAConversationWithoutAModelAcceptsAModelChoice(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	id := c.agentIDForTest(t, e)
	e.rt.noModel, e.rt.revs[id] = map[int64]bool{id: true}, 0
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), map[string]any{"provider": "backup", "model_id": "b-1"})
	if e.rt.models[id].Provider != "backup" || e.rt.noModel[id] {
		t.Fatalf("the model is %+v after the choice, want backup", e.rt.models[id])
	}
}

func TestContinueModelsOfferOnlyWhatTheFilterKeepsAndAFailingFilterIsAServerError(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	listing := path(ws, fmt.Sprintf("/%d/continue-models", c.ID))
	var asked []Principal
	fail := false
	e.svc.SetModelFilter(func(_ context.Context, workspace, user int64, choices []providers.Choice) ([]providers.Choice, error) {
		asked = append(asked, Principal{Workspace: workspace, User: user})
		if fail {
			return nil, errors.New("policy unreadable")
		}
		return choices[:1], nil
	})
	got := decode[ContinueModels](t, owner.expect(http.StatusOK, http.MethodGet, listing, nil)).Providers
	if len(got) != 1 || got[0].Provider != e.runnable[0].Provider {
		t.Fatalf("listed %+v, want only the first provider", got)
	}
	if len(asked) != 1 || asked[0].Workspace != ws || asked[0].User != c.Owner.ID {
		t.Fatalf("filter asked %+v", asked)
	}
	fail = true
	owner.expect(http.StatusInternalServerError, http.MethodGet, listing, nil)
}
