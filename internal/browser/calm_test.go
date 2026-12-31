package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"
	"time"
)

type hangingBrowser struct {
	log   callLog
	mu    sync.Mutex
	out   io.Writer
	tabs  []string
	stuck chan struct{}
	stays bool
}

func (h *hangingBrowser) write(v any) {
	msg, _ := json.Marshal(v)
	h.mu.Lock()
	defer h.mu.Unlock()
	_, _ = h.out.Write(append(msg, 0))
}

func (h *hangingBrowser) event(method string) {
	h.write(map[string]any{"method": method, "sessionId": "s1", "params": map[string]any{}})
}

func (h *hangingBrowser) open() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.tabs)
}

func (h *hangingBrowser) shut(tab string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tabs = slices.DeleteFunc(h.tabs, func(id string) bool { return id == tab })
}

func (h *hangingBrowser) answer(method, target string) (any, *cdpError) {
	info := func(id string) map[string]any {
		return map[string]any{"targetId": id, "type": "page", "url": "https://example.com/"}
	}
	switch method {
	case "Input.dispatchKeyEvent", "Runtime.evaluate":
		<-h.stuck
	case "Target.attachToTarget":
		return map[string]any{"sessionId": "s1"}, nil
	case "Target.getTargets":
		infos := []map[string]any{}
		for _, id := range h.open() {
			infos = append(infos, info(id))
		}
		return map[string]any{"targetInfos": infos}, nil
	case "Target.getTargetInfo":
		if !slices.Contains(h.open(), target) {
			return nil, &cdpError{Code: -32602, Message: "No target with given id found"}
		}
		return map[string]any{"targetInfo": info(target)}, nil
	case "Target.createTarget":
		h.mu.Lock()
		h.tabs = append(h.tabs, "blank")
		h.mu.Unlock()
		return map[string]any{"targetId": "blank"}, nil
	case "Target.closeTarget":
		if !h.stays {
			h.shut(target)
		}
	}
	return map[string]any{}, nil
}

func newHangingBrowser(t *testing.T, kind Kind) (*hangingBrowser, *instance) {
	t.Helper()
	toR, toW := io.Pipe()
	fromR, fromW := io.Pipe()
	h := &hangingBrowser{out: fromW, tabs: []string{"T1"}, stuck: make(chan struct{})}
	go func() {
		defer fromW.Close()
		for br := bufio.NewReader(toR); ; {
			msg, err := readMessage(br)
			if err != nil {
				return
			}
			var m struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
				Params struct {
					TargetID string `json:"targetId"`
				} `json:"params"`
			}
			_ = json.Unmarshal(msg, &m)
			h.log.add(m.Method)
			go func() {
				res, failed := h.answer(m.Method, m.Params.TargetID)
				if failed != nil {
					h.write(map[string]any{"id": m.ID, "error": failed})
					return
				}
				h.write(map[string]any{"id": m.ID, "result": res})
			}()
		}
	}()
	c := newCDP(toW, fromR)
	t.Cleanup(func() { _ = c.Close() })
	b := newInstance(kind, c)
	b.pageWait, b.windowWait, b.frozenWait = time.Second, 300*time.Millisecond, time.Hour
	return h, b
}

func (h *hangingBrowser) wake() { close(h.stuck) }

func pressUnanswered(t *testing.T, h *hangingBrowser, b *instance, kind Kind) {
	t.Helper()
	if _, err := b.do(t.Context(), Action{Op: OpPress, Browser: kind, Tab: "T1", Key: "Enter"}); !errors.Is(err, errActionSilent) {
		t.Fatalf("a key on a page that hangs: %v", err)
	}
	h.sentKey(t)
}

func (h *hangingBrowser) sentKey(t *testing.T) {
	t.Helper()
	if h.log.count("Input.dispatchKeyEvent") != 1 {
		t.Fatal("the key never reached the page")
	}
}

func calmed(t *testing.T, b *instance) <-chan time.Time {
	t.Helper()
	at := make(chan time.Time, 1)
	go func() {
		if _, err := b.do(t.Context(), Action{Op: OpCalm, Browser: Personal, Running: true}); err != nil && t.Context().Err() == nil {
			t.Errorf("calm: %v", err)
		}
		at <- time.Now()
	}()
	return at
}

func soon(t *testing.T, at <-chan time.Time) time.Time {
	t.Helper()
	select {
	case when := <-at:
		return when
	case <-time.After(5 * time.Second):
		t.Fatal("the browser never became calm")
		return time.Time{}
	}
}

func TestABrowserIsCalmOnlyAfterAGivenUpInputCanDoNothingMore(t *testing.T) {
	for name, c := range map[string]struct {
		end   func(h *hangingBrowser)
		waits bool
	}{
		"the page answers":        {(*hangingBrowser).wake, true},
		"the page shows a dialog": {func(h *hangingBrowser) { h.event("Page.javascriptDialogOpening") }, true},
		"the page crashes":        {func(h *hangingBrowser) { h.event("Inspector.targetCrashed") }, true},
		"the tab is closed":       {func(h *hangingBrowser) { h.shut("T1") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, b := newHangingBrowser(t, Personal)
			pressUnanswered(t, h, b, Personal)
			at := calmed(t, b)
			select {
			case <-at:
				t.Fatal("calm while the page may still handle the key")
			case <-time.After(400 * time.Millisecond):
			}
			ended := time.Now()
			c.end(h)
			took := soon(t, at).Sub(ended)
			if c.waits && took < b.windowWait {
				t.Errorf("calm %s later, while the page could still open a window", took)
			}
			if h.log.count("Target.closeTarget") != 0 {
				t.Error("the tab was closed")
			}
		})
	}
}

func TestAnInputWhoseCallerLeftIsWaitedForToo(t *testing.T) {
	h, b := newHangingBrowser(t, Personal)
	b.pageWait = time.Hour
	ctx, leave := context.WithTimeout(t.Context(), time.Second)
	defer leave()
	if _, err := b.do(ctx, Action{Op: OpPress, Browser: Personal, Tab: "T1", Key: "Enter"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	h.sentKey(t)
	at := calmed(t, b)
	select {
	case <-at:
		t.Fatal("calm while the page may still handle the key")
	case <-time.After(400 * time.Millisecond):
	}
	h.wake()
	soon(t, at)
}

func TestAPageThatNeverAnswersIsClosedAndAnotherTabKept(t *testing.T) {
	h, b := newHangingBrowser(t, Personal)
	b.frozenWait = 500 * time.Millisecond
	pressUnanswered(t, h, b, Personal)
	gaveUp := time.Now()
	if took := soon(t, calmed(t, b)).Sub(gaveUp); took < 400*time.Millisecond {
		t.Errorf("the page had only %s to answer", took)
	}
	if tabs := h.open(); !slices.Equal(tabs, []string{"blank"}) {
		t.Errorf("the tabs left: %v", tabs)
	}
}

func TestAFrozenPageThatStaysOpenIsAnError(t *testing.T) {
	h, b := newHangingBrowser(t, Personal)
	h.stays, b.frozenWait = true, 0
	pressUnanswered(t, h, b, Personal)
	if _, err := b.do(t.Context(), Action{Op: OpCalm, Browser: Personal, Running: true}); !errors.Is(err, errTabStays) {
		t.Fatalf("a frozen page that can't be closed: %v", err)
	}
}

func TestABrowserWithNothingUnansweredIsCalmAtOnce(t *testing.T) {
	h, b := newHangingBrowser(t, Personal)
	h.wake()
	b.windowWait = time.Hour
	if _, err := b.do(t.Context(), Action{Op: OpPress, Browser: Personal, Tab: "T1", Key: "Enter"}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	soon(t, calmed(t, b))
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("calm took %s", took)
	}
	h, b = newHangingBrowser(t, Testing)
	pressUnanswered(t, h, b, Testing)
	if len(b.inputs) != 0 || h.log.count("Inspector.enable") != 0 {
		t.Error("the testing browser, which nobody takes over, is watched")
	}
}
