package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
)

var movingTools = []string{"browser_open", "browser_navigate", "browser_click", "browser_type", "browser_press", "browser_close", "browser_help"}

func quickControl(s *Service) {
	s.times = controlTimes{
		wait: 50 * time.Millisecond, cut: 200 * time.Millisecond, settle: time.Millisecond,
		idle: time.Hour, tick: 10 * time.Millisecond, silent: time.Hour, answer: time.Hour,
	}
}

func tell(t *testing.T, ws *websocket.Conn, m controlMessage) {
	t.Helper()
	if err := websocket.JSON.Send(ws, m); err != nil {
		t.Fatal(err)
	}
}

func hears(t *testing.T, ws *websocket.Conn, want controlMessage) {
	t.Helper()
	hearsWithin(t, ws, want, 5*time.Second)
}

func hearsWithin(t *testing.T, ws *websocket.Conn, want controlMessage, limit time.Duration) {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(limit))
	defer func() { _ = ws.SetReadDeadline(time.Time{}) }()
	for {
		var f liveFrame
		if err := liveFrames.Receive(ws, &f); err != nil {
			t.Fatalf("waiting for %+v: %v", want, err)
		}
		var m controlMessage
		if f.text && json.Unmarshal(f.data, &m) == nil && m == want {
			return
		}
	}
}

func (e *env) call(ctx context.Context, user int64, tool, args string) error {
	_, err := e.svc.Call(ctx, 1, user, 1, tool, json.RawMessage(args))
	return err
}

func (e *env) free(user int64) bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if e.call(context.Background(), user, "browser_click", actingCalls["browser_click"]) == nil {
			return true
		}
	}
	return false
}

func inControl(t *testing.T) (e *env, owner, member *client, ws *websocket.Conn) {
	t.Helper()
	e = newEnv(t, newFake(), nil)
	quickControl(e.svc)
	owner, member = e.setup()
	ws = openLive(t, liveServer(t, e.h), owner)
	t.Cleanup(func() { _ = ws.Close() })
	return e, owner, member, ws
}

func take(t *testing.T, ws *websocket.Conn, id int64) {
	t.Helper()
	tell(t, ws, controlMessage{Type: controlTake, ID: id})
	hears(t, ws, controlMessage{Type: controlTaken, ID: id})
}

func TestControlHoldsEveryToolThatMovesThePersonsBrowser(t *testing.T) {
	e, owner, member, ws := inControl(t)
	if !e.free(owner.id) {
		t.Fatal("watching alone holds the agent")
	}
	take(t, ws, 1)
	before := len(e.b.actions)
	for _, tool := range movingTools {
		err := e.call(t.Context(), owner.id, tool, actingCalls[tool])
		var r *agenttools.Refusal
		if !errors.As(err, &r) || r.Code != apierr.CodeBrowserUserInControl || r.Message != errUserInControl.Msg || r.Status != http.StatusConflict {
			t.Errorf("%s while the person has control: %v", tool, err)
		}
	}
	if len(e.b.actions) != before {
		t.Fatalf("%d actions reached the browser", len(e.b.actions)-before)
	}
	for name, err := range map[string]error{
		"the tabs":            e.call(t.Context(), owner.id, "browser_tabs", `{}`),
		"a snapshot":          e.call(t.Context(), owner.id, "browser_snapshot", actingCalls["browser_snapshot"]),
		"the testing browser": e.call(t.Context(), owner.id, "browser_open", `{"browser":"testing","url":"https://example.com"}`),
		"another person":      e.call(t.Context(), member.id, "browser_click", actingCalls["browser_click"]),
	} {
		if err != nil {
			t.Errorf("%s while the person has control: %v", name, err)
		}
	}
}

func TestAHeldToolGoesOnWhenControlIsGivenBackSoon(t *testing.T) {
	e, owner, _, ws := inControl(t)
	e.svc.times.wait = 10 * time.Second
	take(t, ws, 1)
	done := make(chan error, 1)
	go func() {
		done <- e.call(context.Background(), owner.id, "browser_click", actingCalls["browser_click"])
	}()
	select {
	case err := <-done:
		t.Fatalf("the click didn't wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	tell(t, ws, controlMessage{Type: controlRelease})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestControlIsConfirmedOnlyAfterTheRunningActionEnded(t *testing.T) {
	e, owner, _, ws := inControl(t)
	entered, leave := make(chan struct{}), make(chan struct{})
	e.b.onAct = func(a browser.Action) {
		if a.Ref == "e9" {
			close(entered)
			<-leave
		}
	}
	first := make(chan error, 1)
	go func() {
		first <- e.call(context.Background(), owner.id, "browser_click", `{"tab":"T1","ref":"e9"}`)
	}()
	<-entered
	tell(t, ws, controlMessage{Type: controlTake, ID: 1})
	said := make(chan struct{})
	go func() {
		hears(t, ws, controlMessage{Type: controlTaken, ID: 1})
		close(said)
	}()
	select {
	case <-said:
		t.Fatal("control was confirmed while a click ran")
	case <-time.After(200 * time.Millisecond):
	}
	close(leave)
	<-said
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestControlWaitsOutAnActionWhoseCallerLeft(t *testing.T) {
	e, owner, _, _ := inControl(t)
	ctx, cancel := context.WithCancel(t.Context())
	e.b.onAct = func(browser.Action) { cancel() }
	_ = e.call(ctx, owner.id, "browser_click", actingCalls["browser_click"])
	began := time.Now()
	release, err := e.svc.turns.hold(t.Context(), owner.id, browser.Personal, 0)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if took := time.Since(began); took < 100*time.Millisecond {
		t.Fatalf("control came %s after an action that may still run", took)
	}
}

func TestControlWaitsWhileAPageMayStillOpenAWindow(t *testing.T) {
	e, owner, _, ws := inControl(t)
	e.svc.times.popup = 400 * time.Millisecond
	for i, tool := range movingTools {
		if err := e.call(t.Context(), owner.id, tool, actingCalls[tool]); err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		ended := time.Now()
		take(t, ws, int64(i+1))
		took := time.Since(ended)
		tell(t, ws, controlMessage{Type: controlRelease})
		input := tool == "browser_click" || tool == "browser_type" || tool == "browser_press"
		if input && took < 300*time.Millisecond {
			t.Errorf("control came %s after %s, while its page could still open a window", took, tool)
		}
		if !input && took > 300*time.Millisecond {
			t.Errorf("control came only %s after %s", took, tool)
		}
		time.Sleep(50 * time.Millisecond)
	}
	began := time.Now()
	for range 3 {
		if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(began); took > 300*time.Millisecond {
		t.Errorf("three clicks in a row took %s: the agent waited for itself", took)
	}
}

func TestControlWaitsForAPageThatMayStillHandleAnInput(t *testing.T) {
	e, owner, _, ws := inControl(t)
	fake := e.svc.b.(*fakeBrowsers)
	calm := make(chan struct{})
	asked := make(chan struct{}, 1)
	fake.mu.Lock()
	fake.onCalm = func() error {
		asked <- struct{}{}
		<-calm
		return nil
	}
	fake.mu.Unlock()
	tell(t, ws, controlMessage{Type: controlTake, ID: 1})
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the browser was not asked whether a page may still act")
	}
	if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserUserInControl {
		t.Errorf("a click while control is on its way: %v", err)
	}
	early := time.AfterFunc(200*time.Millisecond, func() { close(calm) })
	hears(t, ws, controlMessage{Type: controlTaken, ID: 1})
	if early.Stop() {
		t.Error("control came while a page could still act")
	}
}

func TestControlIsRefusedWhenAPageCannotBeMadeHarmless(t *testing.T) {
	e, owner, _, ws := inControl(t)
	fake := e.svc.b.(*fakeBrowsers)
	fake.mu.Lock()
	fake.onCalm = func() error { return errors.New("the page stays") }
	fake.mu.Unlock()
	tell(t, ws, controlMessage{Type: controlTake, ID: 1})
	if heardTaken(ws) {
		t.Fatal("control was confirmed")
	}
	if !e.free(owner.id) {
		t.Error("the agent stayed held")
	}
	fake.mu.Lock()
	fake.onCalm = func() error { return browser.ErrNotRunning }
	fake.mu.Unlock()
	again := openLive(t, liveServer(t, e.h), owner)
	defer again.Close()
	take(t, again, 1)
}

func heardTaken(ws *websocket.Conn) bool {
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var f liveFrame
		if err := liveFrames.Receive(ws, &f); err != nil {
			return errors.Is(err, os.ErrDeadlineExceeded)
		}
		var m controlMessage
		if f.text && json.Unmarshal(f.data, &m) == nil && m.Type == controlTaken {
			return true
		}
	}
}

func TestTheAgentIsToldThatAnUnansweredActionMayHaveWorked(t *testing.T) {
	for _, tool := range []string{"browser_click", "browser_type", "browser_press", "browser_snapshot"} {
		said := "the page stopped answering, so what follows is told as it is"
		var r *agenttools.Refusal
		if err := toolError(t.Context(), tool, errors.New(said), false); !errors.As(err, &r) || r.Message != said {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

func TestControlEnds(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, e *env, owner *client, ws *websocket.Conn){
		"given back": func(t *testing.T, _ *env, _ *client, ws *websocket.Conn) {
			tell(t, ws, controlMessage{Type: controlRelease})
		},
		"the page closes": func(_ *testing.T, _ *env, _ *client, ws *websocket.Conn) { _ = ws.Close() },
		"the login ends": func(t *testing.T, _ *env, owner *client, _ *websocket.Conn) {
			expect(t, owner.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, owner, _, ws := inControl(t)
			take(t, ws, 1)
			if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserUserInControl {
				t.Fatalf("in control: %v", err)
			}
			end(t, e, owner, ws)
			if !e.free(owner.id) {
				t.Fatal("the agent stayed held")
			}
		})
	}
	t.Run("access is lost", func(t *testing.T) {
		old := liveRecheck
		liveRecheck = time.Hour
		t.Cleanup(func() { liveRecheck = old })
		e := newEnv(t, newFake(), nil)
		quickControl(e.svc)
		owner, member := e.setup()
		ws := openLive(t, liveServer(t, e.h), member)
		defer ws.Close()
		take(t, ws, 1)
		expect(t, owner.do(http.MethodPost, "/api/workspaces/1/members/2/disable", nil), http.StatusNoContent)
		if !liveEnds(ws) || !e.free(member.id) {
			t.Fatal("a disabled member's control stayed")
		}
	})
}

func TestControlOfAPageThatStoppedAnsweringEndsWithItsView(t *testing.T) {
	e, owner, _, ws := inControl(t)
	e.svc.times.silent = time.Second
	take(t, ws, 1)
	for began := time.Now(); time.Since(began) < 1500*time.Millisecond; {
		hears(t, ws, controlMessage{Type: controlPing})
		tell(t, ws, controlMessage{Type: "pong"})
	}
	if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserUserInControl {
		t.Fatalf("a page that answers lost control: %v", err)
	}
	if !liveEnds(ws) || !e.free(owner.id) {
		t.Fatal("a silent page kept the browser")
	}
}

func TestIdleControlGoesBackToTheAgent(t *testing.T) {
	t.Run("the page answers", func(t *testing.T) {
		e, owner, _, ws := inControl(t)
		e.svc.times.idle = time.Second
		take(t, ws, 7)
		for began := time.Now(); time.Since(began) < 1500*time.Millisecond; {
			hears(t, ws, controlMessage{Type: controlPing})
			tell(t, ws, controlMessage{Type: controlInput})
		}
		if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserUserInControl {
			t.Fatalf("a person who types lost control: %v", err)
		}
		hears(t, ws, controlMessage{Type: controlIdle, ID: 7})
		if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserUserInControl {
			t.Fatalf("the agent acted before the page stopped its input: %v", err)
		}
		tell(t, ws, controlMessage{Type: controlRelease})
		if !e.free(owner.id) {
			t.Fatal("the agent stayed held")
		}
		if _, err := ws.Write([]byte("still\n")); err != nil || readLine(t, ws) != "still" {
			t.Fatalf("the view didn't go on: %v", err)
		}
	})
	t.Run("the page doesn't answer", func(t *testing.T) {
		e, owner, _, ws := inControl(t)
		e.svc.times.idle, e.svc.times.answer = 20*time.Millisecond, 50*time.Millisecond
		take(t, ws, 1)
		if !liveEnds(ws) || !e.free(owner.id) {
			t.Fatal("a page that ignores the notice kept the browser")
		}
	})
}

func TestTwoViewsInControlHoldTheAgentUntilBothGiveBack(t *testing.T) {
	e := newEnv(t, newFake(), nil)
	quickControl(e.svc)
	owner, _ := e.setup()
	srv := liveServer(t, e.h)
	one, two := openLive(t, srv, owner), openLive(t, srv, owner)
	defer one.Close()
	defer two.Close()
	take(t, one, 1)
	take(t, two, 1)
	tell(t, one, controlMessage{Type: controlRelease})
	time.Sleep(50 * time.Millisecond)
	if err := e.call(t.Context(), owner.id, "browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserUserInControl {
		t.Fatalf("the second view still has control: %v", err)
	}
	_ = two.Close()
	if !e.free(owner.id) {
		t.Fatal("the agent stayed held")
	}
}

func TestControlOnTheServerDoesNotHoldABrowserOnAComputer(t *testing.T) {
	d := newDispatchEnv(t)
	quickControl(d.svc)
	release, err := d.svc.turns.hold(t.Context(), d.owner.id, browser.Personal, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := d.call("browser_click", actingCalls["browser_click"]); err != nil || d.comp.did.Load() != 1 {
		t.Fatalf("%v after %d actions", err, d.comp.did.Load())
	}
}
