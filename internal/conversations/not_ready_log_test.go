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
