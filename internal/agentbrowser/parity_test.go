package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

func TestAServersBadRequestIsAnsweredBeforeTheAccountIsLooked(t *testing.T) {
	e := newEnv(t, newFake(), nil)
	owner, _ := e.setup()
	e.svc.account = func(context.Context, int64) (cliowner.Account, error) {
		return cliowner.Account{}, browser.ErrUnreachable
	}
	for _, route := range []string{"/start", "/stop"} {
		rec := owner.do(http.MethodPost, "/api/me/browser"+route, map[string]string{"browser": "invalid"})
		if rec.Code != http.StatusBadRequest || codeOf(t, rec) != "bad_request" {
			t.Errorf("%s: %d %s, want 400 bad_request", route, rec.Code, rec.Body)
		}
	}
	_, err := e.svc.Call(t.Context(), 1, owner.id, 1, "browser_type", json.RawMessage(`{"tab":"T1","ref":"e1"}`))
	var refusal *agenttools.Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusBadRequest || refusal.Message != "text is needed" {
		t.Errorf("tool: %v, want 400 text is needed", err)
	}
}

type statusLoss struct{ *fakeBrowsers }

func (*statusLoss) Status(context.Context, cliowner.Account) (map[browser.Kind]browser.State, error) {
	return nil, browser.ErrUnreachable
}

func TestAServerStartWhoseStatusReadFailsIsTheStatusError(t *testing.T) {
	e := newEnv(t, &statusLoss{newFake()}, nil)
	owner, _ := e.setup()
	rec := owner.do(http.MethodPost, "/api/me/browser/start", map[string]string{"browser": "personal"})
	if rec.Code != http.StatusServiceUnavailable || codeOf(t, rec) != string(apierr.CodeCLIWorkerNotReady) {
		t.Errorf("%d %s, want 503 cli_worker_not_ready", rec.Code, rec.Body)
	}
}

type statusCounting struct {
	*fakeBrowsers
	calls atomic.Int64
}

func (f *statusCounting) Status(ctx context.Context, a cliowner.Account) (map[browser.Kind]browser.State, error) {
	f.calls.Add(1)
	return f.fakeBrowsers.Status(ctx, a)
}

func TestAServerStatusChecksTheChoiceAfterTheAccountBeforeTheManager(t *testing.T) {
	l := newLocEnv(t)
	stub := &stubNodes{Service: l.nodes, remote: &computerFake{fakeBrowsers: newFake()}}
	stub.online.Store(true)
	node := l.node(l.owner.id, l.ws)
	manager := &statusCounting{fakeBrowsers: l.b}
	svc := New(manager, nil, func(ctx context.Context, user int64) (cliowner.Account, error) {
		l.choose(node)
		return testAccount(ctx, user)
	}).WithNodes(stub)
	st, err := svc.status(t.Context(), l.owner.id)
	if got := manager.calls.Load(); got != 0 {
		t.Errorf("the server's manager was asked %d times after a computer was chosen (%v, %+v)", got, err, st)
	}
}

func TestTheStartReplyOfAComputerKeepsTheLocationItWasStartedOn(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.onStart = func() {
		if err := d.nodes.ChooseBrowserServer(context.Background(), d.owner.id); err != nil {
			t.Error(err)
		}
	}
	rec := d.owner.do(http.MethodPost, base+"/start", map[string]string{"browser": "personal"})
	st := decode[Status](t, rec)
	if st.Location == nil || st.Location.Kind != browser.OnComputer || st.Location.NodeID != d.node {
		t.Errorf("the computer's reply was labeled %+v", st.Location)
	}
}

func TestAClickWhoseTabVanishedAfterItIsUnconfirmed(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.doErr = browser.ErrNoTab
	_, err := d.call("browser_click", `{"tab":"T1","ref":"e1"}`)
	var r *agenttools.Refusal
	if !errors.As(err, &r) || !strings.Contains(r.Message, "may or may not have happened") {
		t.Errorf("%v, want an unconfirmed outcome", err)
	}
	_, err = d.call("browser_snapshot", `{"tab":"T1"}`)
	if !errors.As(err, &r) || strings.Contains(r.Message, "may or may not have happened") {
		t.Errorf("a read: %v", err)
	}
}

func TestACallTheComputerNeverReceivedHasNoUnconfirmedNote(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.doErr = &browser.Withdrawn{Err: browser.ErrNodeOffline}
	_, err := d.call("browser_click", `{"tab":"T1","ref":"e1"}`)
	var r *agenttools.Refusal
	if !errors.As(err, &r) || r.Code != apierr.CodeBrowserNodeOffline || strings.Contains(r.Message, "may or may not have happened") {
		t.Errorf("%v, want the offline answer for a call that was never sent", err)
	}
	d.comp.doErr = &browser.Withdrawn{Err: browser.ErrNodeOffline, Sent: true}
	_, err = d.call("browser_click", `{"tab":"T1","ref":"e1"}`)
	if !errors.As(err, &r) || !strings.Contains(r.Message, "may or may not have happened") {
		t.Errorf("%v, want an unconfirmed outcome for a call that was sent", err)
	}
}

func TestEachPageChangingToolHasTheUnconfirmedNoteWhenItFailsAfterTheSend(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.doErr = browser.ErrNodeFailed
	want := map[string]string{
		"browser_open": `{"url":"https://example.com"}`, "browser_navigate": `{"tab":"T1","url":"https://example.com"}`,
		"browser_click": `{"tab":"T1","ref":"e1"}`, "browser_type": `{"tab":"T1","ref":"e1","text":"a"}`,
		"browser_press": `{"tab":"T1","key":"Enter"}`, "browser_close": `{"tab":"T1"}`,
		"browser_help": `{"tab":"T1","reason":"login","message":"sign in"}`,
	}
	for tool, args := range want {
		_, err := d.call(tool, args)
		var r *agenttools.Refusal
		if !errors.As(err, &r) || !strings.Contains(r.Message, "may or may not have happened") {
			t.Errorf("%s: %v", tool, err)
		}
	}
	for _, tool := range []string{"browser_tabs", "browser_snapshot"} {
		args := `{"tab":"T1"}`
		if tool == "browser_tabs" {
			args = `{}`
		}
		_, err := d.call(tool, args)
		var r *agenttools.Refusal
		if !errors.As(err, &r) || strings.Contains(r.Message, "may or may not have happened") {
			t.Errorf("%s: %v", tool, err)
		}
	}
}
