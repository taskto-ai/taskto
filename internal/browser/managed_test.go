package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func TestManagedDesktopHandoverAndIdle(t *testing.T) {
	pin := cliowner.Account{User: 7, Identity: nodePinIdentity}
	fc, w, r := newFakeChrome(t, func(c fakeCommand) (any, *cdpError) {
		tab := targetInfo{TargetID: "tab1", Type: "page", URL: "about:blank"}
		switch c.Method {
		case "Target.getTargetInfo":
			return map[string]any{"targetInfo": tab}, nil
		case "Target.getTargets":
			return map[string]any{"targetInfos": []targetInfo{tab}}, nil
		case "Target.attachToTarget":
			return map[string]string{"sessionId": "attached"}, nil
		}
		return nil, nil
	})
	client := newCDP(w, r)
	var clock atomic.Int64
	var starts atomic.Int32
	var display atomic.Bool
	host := &managedDesktop{
		available: func(kind Kind) bool { return kind == Testing || display.Load() },
		open: func(ctx context.Context, a cliowner.Account, kind Kind) (*cdp, io.Closer, error) {
			if a != pin || kind != Personal || starts.Add(1) != 1 {
				return nil, nil, ErrUnavailable
			}
			return client, client, nil
		},
	}
	now := func() time.Time { return time.Unix(clock.Load(), 0) }
	m := newManager(Config{Now: now, Tick: time.Hour}, host)
	defer m.Close()
	h, err := NewNodeHandler(m, pin, func(context.Context, Kind) string { return "no_display" })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	const path = "/browser/users/7"
	status := func() State {
		code, body := nodeCall(t, srv, "GET", path, "", nil)
		var states map[Kind]State
		if code != 200 || json.Unmarshal([]byte(body), &states) != nil || !states[Testing].Available {
			t.Fatalf("status %d %s", code, body)
		}
		return states[Personal]
	}
	post := func(route, body string, want int) {
		code, out := nodeCall(t, srv, "POST", path+route, body, nil)
		if code != want {
			t.Fatalf("%s returned %d %s", route, code, out)
		}
	}
	if s := status(); s.Reason != "no_display" || s.Available || s.Live {
		t.Fatal(s)
	}
	const start = `{"browser":"personal"}`
	post("/start", start, 409)
	if starts.Load() != 0 {
		t.Fatal("headless fallback")
	}
	display.Store(true)
	post("/start", start, 204)
	if _, err := m.OpenLive(t.Context(), pin); !errors.Is(err, ErrNoLiveView) {
		t.Fatal(err)
	}
	if err := m.Start(t.Context(), pin, Personal, WithRoute(make([]byte, RouteSecretSize))); !errors.Is(err, ErrRouteUnavailable) {
		t.Fatal(err)
	}
	if s := status(); !s.Running || !s.Available || s.Live || s.StopsAt == nil || !s.StopsAt.Equal(now().Add(30*time.Minute)) {
		t.Fatal(s)
	}
	clock.Store(29 * 60)
	const front = `{"browser":"personal","op":"front","tab":"tab1"}`
	post("/do", front, 200)
	if got := fc.commands("Target.activateTarget"); len(got) != 1 || string(got[0].Params) != `{"targetId":"tab1"}` || !slices.Equal(fc.order("attached"), []string{"Page.bringToFront"}) {
		t.Fatal("the handover did not raise the requested tab")
	}
	post("/do", `{"browser":"personal","op":"close","tab":"tab1"}`, 409)
	if len(fc.commands("Target.closeTarget")) != 0 {
		t.Fatal("closed the person's tab")
	}
	display.Store(false)
	post("/do", front, 409)
	display.Store(true)
	clock.Store(58 * 60)
	m.sweep(now())
	if s := status(); !s.Running || s.StopsAt == nil || s.StopsAt.Unix() != 59*60 {
		t.Fatal(s)
	}
	clock.Store(59 * 60)
	m.sweep(now())
	select {
	case <-fc.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("idle browser was not closed")
	}
	if status().Running || starts.Load() != 1 {
		t.Fatal("status extended or restarted the session")
	}
}

func TestManagedDesktopShutdownCancelsStart(t *testing.T) {
	started := make(chan struct{})
	m := newManager(Config{}, &managedDesktop{
		available: func(Kind) bool { return true },
		open: func(ctx context.Context, _ cliowner.Account, _ Kind) (*cdp, io.Closer, error) {
			close(started)
			<-ctx.Done()
			return nil, nil, ctx.Err()
		},
	})
	pin := cliowner.Account{User: 7, Identity: nodePinIdentity}
	result := make(chan error, 1)
	go func() { result <- m.Start(t.Context(), pin, Testing) }()
	<-started
	m.Close()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Start(t.Context(), pin, Testing); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}
