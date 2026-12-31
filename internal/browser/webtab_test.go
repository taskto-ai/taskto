package browser

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(method string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, method)
}

func (l *callLog) count(method string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.calls {
		if c == method {
			n++
		}
	}
	return n
}

var pageURLs = map[string]string{
	"settings": "chrome://settings",
	"file":     "file:///etc/hosts",
	"source":   "view-source:https://example.com/",
	"ext":      "chrome-extension://abc/page.html",
	"web":      "https://example.com/a",
	"plain":    "http://example.com/",
	"blank":    "about:blank",
	"fresh":    "",
}

func webTabBrowser(t *testing.T, log *callLog) *instance {
	t.Helper()
	c := fakeBrowser(t, func(method string, params json.RawMessage) (any, *cdpError) {
		log.add(method)
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		switch method {
		case "Target.getTargetInfo":
			return map[string]any{"targetInfo": map[string]any{"targetId": p.TargetID, "type": "page", "title": "Title of " + p.TargetID, "url": pageURLs[p.TargetID]}}, nil
		case "Target.getTargets":
			var infos []map[string]any
			for id, u := range pageURLs {
				infos = append(infos, map[string]any{"targetId": id, "type": "page", "title": "Title of " + id, "url": u})
			}
			return map[string]any{"targetInfos": infos}, nil
		case "Target.attachToTarget":
			return map[string]any{"sessionId": "s-" + p.TargetID}, nil
		case "Runtime.evaluate":
			return map[string]any{"result": map[string]any{"type": "string", "value": "complete"}}, nil
		}
		return map[string]any{}, nil
	})
	return newInstance(Personal, c)
}

func TestToolsRefuseNonWebTabs(t *testing.T) {
	ctx := context.Background()
	ops := []Action{
		{Op: OpSnapshot, Browser: Personal},
		{Op: OpClick, Browser: Personal, Ref: "e1"},
		{Op: OpType, Browser: Personal, Ref: "e1", Text: "x"},
		{Op: OpPress, Browser: Personal, Key: "Enter"},
		{Op: OpFront, Browser: Personal},
	}
	for _, tab := range []string{"settings", "file", "source", "ext"} {
		for _, a := range ops {
			log := &callLog{}
			b := webTabBrowser(t, log)
			a.Tab = tab
			if _, err := b.do(ctx, a); !errors.Is(err, ErrNoTab) {
				t.Errorf("%s on %s: %v", a.Op, pageURLs[tab], err)
			}
			for _, method := range []string{"Target.attachToTarget", "Runtime.evaluate", "Input.dispatchMouseEvent", "Input.dispatchKeyEvent", "Input.insertText", "Page.bringToFront", "Target.activateTarget"} {
				if log.count(method) != 0 {
					t.Errorf("%s on %s still called %s", a.Op, pageURLs[tab], method)
				}
			}
		}
	}
	for _, tab := range []string{"web", "plain", "blank", "fresh"} {
		b := webTabBrowser(t, &callLog{})
		if _, err := b.do(ctx, Action{Op: OpFront, Browser: Personal, Tab: tab}); err != nil {
			t.Errorf("front on %q: %v", pageURLs[tab], err)
		}
	}
	log := &callLog{}
	b := webTabBrowser(t, log)
	if _, err := b.do(ctx, Action{Op: OpNavigate, Browser: Personal, Tab: "settings", URL: "https://example.com/"}); err != nil {
		t.Errorf("moving the person's page to a web address: %v", err)
	}
	if log.count("Page.navigate") != 1 {
		t.Error("the navigation was not sent")
	}
}

func TestTabsListNonWebPagesByScheme(t *testing.T) {
	b := webTabBrowser(t, &callLog{})
	tabs, err := b.tabs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Tab{}
	for _, tab := range tabs {
		got[tab.ID] = tab
	}
	for id, url := range map[string]string{"settings": "chrome:", "file": "file:", "source": "view-source:", "ext": "chrome-extension:"} {
		if got[id].URL != url || got[id].Title != "" {
			t.Errorf("%s is listed as %+v", id, got[id])
		}
	}
	for _, id := range []string{"web", "plain", "blank", "fresh"} {
		if got[id].URL != pageURLs[id] || got[id].Title != "Title of "+id {
			t.Errorf("%s is listed as %+v", id, got[id])
		}
	}
}

func TestCancelledContextSendsNothing(t *testing.T) {
	log := &callLog{}
	c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
		log.add(method)
		return map[string]any{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Call(ctx, "", "Browser.getVersion", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.calls) != 0 {
		t.Fatalf("a cancelled call was sent: %v", log.calls)
	}
}

type flagContext struct {
	context.Context
	cancelled atomic.Bool
}

func (c *flagContext) Err() error {
	if c.cancelled.Load() {
		return context.Canceled
	}
	return nil
}

func TestCancelledActionSendsNoMoreCommands(t *testing.T) {
	log := &callLog{}
	ctx := &flagContext{Context: context.Background()}
	c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
		log.add(method)
		if method == "Input.dispatchKeyEvent" {
			ctx.cancelled.Store(true)
		}
		return map[string]any{}, nil
	})
	b := newInstance(Personal, c)
	if err := b.press(ctx, "T1", "session", "Enter"); !errors.Is(err, context.Canceled) {
		t.Fatalf("press: %v", err)
	}
	if n := log.count("Input.dispatchKeyEvent"); n != 1 {
		t.Fatalf("%d key events were sent after the cancellation", n-1)
	}
}

func TestACallCancelledWhileWaitingForTheWriterIsNeverWritten(t *testing.T) {
	log := &callLog{}
	c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
		log.add(method)
		return map[string]any{}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.wmu.Lock()
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx, "", "Browser.getVersion", nil, nil) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		waiting := len(c.pending) == 1
		c.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the call never reached the writer")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	c.wmu.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if n := len(log.calls); n != 0 {
		t.Fatalf("a call cancelled before its write was sent: %v", log.calls)
	}
}

func TestATabThatBecomesNonWebBeforeTheAttachIsRefused(t *testing.T) {
	for _, op := range []Op{OpSnapshot, OpClick, OpType, OpPress, OpFront} {
		log := &callLog{}
		var lookups atomic.Int32
		c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
			log.add(method)
			switch method {
			case "Target.getTargetInfo":
				url := "https://example.com/"
				if lookups.Add(1) > 1 {
					url = "chrome://settings"
				}
				return map[string]any{"targetInfo": map[string]any{"targetId": "t", "type": "page", "url": url}}, nil
			case "Target.attachToTarget":
				return map[string]any{"sessionId": "s"}, nil
			}
			return map[string]any{}, nil
		})
		b := newInstance(Personal, c)
		if _, err := b.do(context.Background(), Action{Op: op, Browser: Personal, Tab: "t", Ref: "e1", Key: "Enter", Text: "x"}); !errors.Is(err, ErrNoTab) {
			t.Errorf("%s: %v", op, err)
		}
		for _, method := range []string{"Target.attachToTarget", "Target.activateTarget", "Page.bringToFront", "Runtime.evaluate"} {
			if log.count(method) != 0 {
				t.Errorf("%s still called %s", op, method)
			}
		}
	}
}

func clickFixture(t *testing.T, log *callLog, onMethod func(string)) *instance {
	t.Helper()
	c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
		log.add(method)
		if onMethod != nil {
			onMethod(method)
		}
		if method == "Runtime.evaluate" {
			return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"X": 10, "Y": 20}}}, nil
		}
		return map[string]any{}, nil
	})
	b := newInstance(Personal, c)
	b.worlds["T1"] = 5
	return b
}

func TestACancelledClickReleasesThePressedButton(t *testing.T) {
	log := &callLog{}
	ctx := &flagContext{Context: context.Background()}
	var presses atomic.Int32
	b := clickFixture(t, log, func(method string) {
		if method == "Input.dispatchMouseEvent" && presses.Add(1) == 2 {
			ctx.cancelled.Store(true)
		}
	})
	if err := b.click(ctx, "T1", "s1", "e1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("click: %v", err)
	}
	if n := log.count("Input.dispatchMouseEvent"); n != 3 {
		t.Fatalf("%d mouse events: want move, press, release", n)
	}
}

func TestAClickCancelledWhileThePressIsUnansweredReleasesTheButton(t *testing.T) {
	log := &callLog{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var events atomic.Int32
	b := clickFixture(t, log, func(method string) {
		if method == "Input.dispatchMouseEvent" && events.Add(1) == 2 {
			cancel()
			time.Sleep(150 * time.Millisecond)
		}
	})
	if err := b.click(ctx, "T1", "s1", "e1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("click: %v", err)
	}
	if n := log.count("Input.dispatchMouseEvent"); n != 3 {
		t.Fatalf("%d mouse events: want move, press, release", n)
	}
}

func TestAClickThatNeverPressedReleasesNothing(t *testing.T) {
	log := &callLog{}
	ctx := &flagContext{Context: context.Background()}
	b := clickFixture(t, log, func(method string) {
		if method == "Input.dispatchMouseEvent" {
			ctx.cancelled.Store(true)
		}
	})
	if err := b.click(ctx, "T1", "s1", "e1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("click: %v", err)
	}
	if n := log.count("Input.dispatchMouseEvent"); n != 1 {
		t.Fatalf("%d mouse events after a cancellation before the press", n)
	}
}

func TestASnapshotThatTheScriptRefusesIsNoTab(t *testing.T) {
	c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
		switch method {
		case "Page.getFrameTree":
			return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "F"}}}, nil
		case "Page.createIsolatedWorld":
			return map[string]any{"executionContextId": 7}, nil
		case "Runtime.evaluate":
			return map[string]any{"result": map[string]any{"type": "object", "subtype": "null", "value": nil}}, nil
		}
		return map[string]any{}, nil
	})
	b := newInstance(Personal, c)
	if _, err := b.snapshot(context.Background(), "T1", "s1"); !errors.Is(err, ErrNoTab) {
		t.Fatalf("a null snapshot: %v", err)
	}
	if _, ok := b.worlds["T1"]; ok {
		t.Error("the refused page's world was kept")
	}
}

func TestAPageThatStopsAnsweringIsGivenUpSoon(t *testing.T) {
	hung := make(chan struct{})
	t.Cleanup(func() { close(hung) })
	for op, stuck := range map[Op]string{
		OpSnapshot: "Page.getFrameTree",
		OpClick:    "Page.bringToFront",
		OpType:     "Page.bringToFront",
		OpPress:    "Input.dispatchKeyEvent",
		OpFront:    "Page.bringToFront",
	} {
		c := fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
			switch method {
			case stuck:
				<-hung
			case "Target.getTargetInfo":
				return map[string]any{"targetInfo": map[string]any{"targetId": "T1", "type": "page", "url": "https://example.com/"}}, nil
			case "Target.attachToTarget":
				return map[string]any{"sessionId": "s1"}, nil
			}
			return map[string]any{}, nil
		})
		b := newInstance(Personal, c)
		b.pageWait = 50 * time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := b.do(ctx, Action{Op: op, Browser: Personal, Tab: "T1", Ref: "e1", Text: "x", Key: "Enter"})
		want := errActionSilent
		if op == OpSnapshot || op == OpFront {
			want = errPageSilent
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", op, err)
		}
		gone, leave := context.WithCancel(context.Background())
		leave()
		if _, err := b.do(gone, Action{Op: op, Browser: Personal, Tab: "T1", Ref: "e1", Text: "x", Key: "Enter"}); !errors.Is(err, context.Canceled) {
			t.Errorf("%s after its caller left: %v", op, err)
		}
		cancel()
	}
}

func TestASiteThatNeverAnswersIsGivenUpAndItsLoadingStopped(t *testing.T) {
	log := &callLog{}
	b := newInstance(Personal, fakeBrowser(t, func(method string, _ json.RawMessage) (any, *cdpError) {
		log.add(method)
		switch method {
		case "Page.navigate":
			time.Sleep(300 * time.Millisecond)
		case "Target.createTarget":
			return map[string]any{"targetId": "T1"}, nil
		case "Target.getTargetInfo":
			return map[string]any{"targetInfo": map[string]any{"targetId": "T1", "type": "page", "url": "https://example.com/"}}, nil
		case "Target.attachToTarget":
			return map[string]any{"sessionId": "s1"}, nil
		}
		return map[string]any{}, nil
	}))
	b.navigateWait = 50 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i, a := range []Action{{Op: OpNavigate, Browser: Personal, Tab: "T1", URL: "https://example.com/"}, {Op: OpOpen, Browser: Personal, URL: "https://example.com/"}} {
		if _, err := b.do(ctx, a); !errors.Is(err, errSiteSilent) {
			t.Errorf("%s: %v", a.Op, err)
		}
		if n := log.count("Page.stopLoading"); n != i+1 {
			t.Errorf("%s: the loading was stopped %d times", a.Op, n-i)
		}
	}
	b.navigateWait = time.Hour
	gone, leave := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer leave()
	if _, err := b.do(gone, Action{Op: OpNavigate, Browser: Personal, Tab: "T1", URL: "https://example.com/"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("after its caller left: %v", err)
	}
}

func TestWaitingForAPageThatCrashedWhileLoadingEnds(t *testing.T) {
	hung := make(chan struct{})
	t.Cleanup(func() { close(hung) })
	b := newInstance(Personal, fakeBrowser(t, func(string, json.RawMessage) (any, *cdpError) {
		<-hung
		return map[string]any{}, nil
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.waitLoad(ctx, "s1", 50*time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("the wait lasted as long as its caller")
	}
}
