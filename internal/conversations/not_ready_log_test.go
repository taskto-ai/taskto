package conversations

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

func TestARequestAnsweredNotReadySaysWhyInTheLog(t *testing.T) {
	hold := func(t *testing.T, e *env, take func(ctx context.Context) (func(), bool)) {
		t.Helper()
		release, ok := take(t.Context())
		if !ok {
			t.Fatal("the conversation is held already")
		}
		t.Cleanup(release)
		e.svc.admitLimit = 20 * time.Millisecond
	}
	for name, tc := range map[string]struct {
		keep   func(t *testing.T, e *env, conversation int64)
		action string
		logged string
	}{
		"the agent runtime is not up": {func(_ *testing.T, e *env, _ int64) {
			e.svc.agent = func(context.Context) (Runtime, error) { return nil, errors.New("still starting") }
		}, "messages", "did not become ready"},
		"the agent runtime refuses": {func(_ *testing.T, e *env, _ int64) { e.rt.submitErr = errTooLate }, "messages", "reason=too_late"},
		"the sharing is held": {func(t *testing.T, e *env, id int64) {
			hold(t, e, func(ctx context.Context) (func(), bool) {
				release, err := e.svc.gate.Change(ctx, id)
				return release, err == nil
			})
		}, "messages", "sharing was held"},
		"the conversation is held": {func(t *testing.T, e *env, id int64) {
			hold(t, e, func(ctx context.Context) (func(), bool) { return e.svc.lock(ctx, id) })
		}, "continue", "conversation was held"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			c := owner.create(ws, nil)
			body := map[string]any{"content": "hello"}
			if tc.action == "continue" {
				body = e.continueBody("script", "script-1", 7)
			}
			tc.keep(t, e, c.ID)
			logs := captureLogs(t)
			expectNotReady(t, owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/%s", c.ID, tc.action)), body))
			if got := logs.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, tc.logged) {
				t.Errorf("the log says %q, want a warning with %q", got, tc.logged)
			}
		})
	}
}

type failingQuestions struct{ askedQuestions }

func (*failingQuestions) Questions(context.Context, int64, int64) ([]cliworker.PermissionRequest, error) {
	return nil, errors.New("the questions are gone")
}

func TestANoteACompletionATrashAndAReminderAnsweredNotReadySayWhyInTheLog(t *testing.T) {
	const text = "text of the note"
	note := map[string]any{"content": text, "request_id": "one"}
	complete := func(c Conversation) map[string]any { return completion(c, true) }
	empty := func(Conversation) map[string]any { return map[string]any{} }
	busyUnknown := func(e *env) { e.rt.busyErr = errors.New("no status") }
	questionsUnknown := func(e *env) { e.svc.SetCLIQuestions(&failingQuestions{}) }
	for name, tc := range map[string]struct {
		keep   func(e *env)
		method string
		action string
		body   func(c Conversation) map[string]any
		logged []string
	}{
		"a note without an answer": {func(e *env) { e.admitsBriefly(); e.rt.err = errors.New("connection reset") }, http.MethodPost, "notes",
			func(Conversation) map[string]any { return note }, []string{"did not answer a note", "connection reset"}},
		"a completion without the runtime's state": {busyUnknown, http.MethodPut, "completion", complete, []string{"whether the conversation is active", "no status"}},
		"a completion without the questions":       {questionsUnknown, http.MethodPut, "completion", complete, []string{"open questions", "the questions are gone"}},
		"a completion that took too long": {func(e *env) { e.svc.listWait = time.Nanosecond }, http.MethodPut, "completion", complete,
			[]string{"whether the conversation is active", "deadline exceeded"}},
		"a trash without the runtime's state": {busyUnknown, http.MethodPost, "trash", empty, []string{"to trash is in use", "no status"}},
		"a reminder without the scheduler":    {func(*env) {}, http.MethodPut, "reminder", empty, []string{"needs the scheduler", "scheduler is off"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			c := owner.create(ws, map[string]any{"title": privateTitle})
			tc.keep(e)
			logs := captureLogs(t)
			expectNotReady(t, owner.do(tc.method, path(ws, fmt.Sprintf("/%d/%s", c.ID, tc.action)), tc.body(c)))
			got := logs.String()
			for _, want := range append(tc.logged, "level=WARN", fmt.Sprintf("conversation=%d", c.ID)) {
				if !strings.Contains(got, want) {
					t.Errorf("the log says %q, want %q in it", got, want)
				}
			}
			for _, private := range []string{text, privateTitle, "owner@example.com"} {
				if strings.Contains(got, private) {
					t.Errorf("the log says %q, which has %q in it", got, private)
				}
			}
		})
	}
}

func TestAConversationsTextThatCannotBeReadForNowSaysWhyInTheLog(t *testing.T) {
	for name, tc := range map[string]struct {
		agent  Agent
		logged string
	}{
		"the agent runtime is off":       {nil, "the agent runtime is off"},
		"the agent runtime is not up":    {func(context.Context) (Runtime, error) { return nil, errors.New("still starting") }, "still starting"},
		"the agent runtime is not there": {func(context.Context) (Runtime, error) { return &fakeRuntime{err: errors.New("connection reset")}, nil }, "connection reset"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			c := owner.create(ws, nil)
			p, err := e.svc.PublicSource(t.Context(), ws, owner.id, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			e.svc.agent = tc.agent
			logs := captureLogs(t)
			var refused *apierr.Error
			if _, err := e.svc.PublicText(t.Context(), p); !errors.As(err, &refused) || refused.Code != apierr.CodeAgentNotReady {
				t.Fatalf("the text was answered with %v, want agent_not_ready", err)
			}
			if got := logs.String(); !strings.Contains(got, "level=WARN") || !strings.Contains(got, tc.logged) || !strings.Contains(got, fmt.Sprintf("conversation=%d", c.ID)) {
				t.Errorf("the log says %q, want a warning with %q", got, tc.logged)
			}
		})
	}
}

func TestTheLogGoesBackWhereItWentAfterATestCapturedIt(t *testing.T) {
	var before bytes.Buffer
	output := log.Writer()
	log.SetOutput(&before)
	t.Cleanup(func() { log.SetOutput(output) })
	t.Run("captured", func(t *testing.T) {
		logs := captureLogs(t)
		slog.Info("inside")
		if !strings.Contains(logs.String(), "inside") {
			t.Fatal("the capture missed a line")
		}
	})
	slog.Info("after")
	if got := before.String(); strings.Contains(got, "inside") || !strings.Contains(got, "after") {
		t.Fatalf("the log got %q, want only the line after the capture", got)
	}
}
