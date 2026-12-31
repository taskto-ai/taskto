package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed snapshot.js
var snapshotJS string

var passwordField = regexp.MustCompile(`\[e\d+\] input password `)

func HasPasswordField(snapshot string) bool { return passwordField.MatchString(snapshot) }

const maxSnapshot = 40 << 10

const (
	loadWait         = 15 * time.Second
	settleWait       = 300 * time.Millisecond
	mouseReleaseWait = 2 * time.Second
	pageWait         = 20 * time.Second
	navigateWait     = 20 * time.Second
	stopLoadingWait  = 2 * time.Second
)

var (
	errPageSilent = errors.New("the page stopped answering: it crashed, or it shows a message that waits for an answer. " +
		"Load it again with browser_navigate, or call browser_help so the user looks at it")
	errActionSilent = errors.New("the page stopped answering, so the click, text or key may or may not have worked. " +
		"Look with browser_snapshot before you repeat it. If that gets no answer either, the page crashed or shows a " +
		"message that waits for an answer: load it again with browser_navigate, or call browser_help so the user looks at it")
	errSiteSilent = errors.New("the page didn't load: the site didn't answer in time, and the loading was stopped")
)

type instance struct {
	kind Kind
	cdp  *cdp

	mu       sync.Mutex
	sessions map[string]string
	worlds   map[string]int64
	agent    map[string]bool
	pageWait time.Duration

	navigateWait time.Duration

	inputs     map[string]*sentInput
	blocked    map[string]time.Time
	watched    map[string]bool
	frozenWait time.Duration
	windowWait time.Duration
}

func newInstance(kind Kind, c *cdp) *instance {
	b := &instance{
		kind: kind, cdp: c, sessions: map[string]string{}, worlds: map[string]int64{}, agent: map[string]bool{},
		pageWait: pageWait, navigateWait: navigateWait,
		inputs: map[string]*sentInput{}, blocked: map[string]time.Time{}, watched: map[string]bool{},
		frozenWait: frozenWait, windowWait: WindowWait,
	}
	c.onEvent(b.noticed)
	return b
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`

	BrowserContextID string `json:"browserContextId"`
}

func (b *instance) tab(t targetInfo) Tab {
	b.mu.Lock()
	defer b.mu.Unlock()
	tab := Tab{ID: t.TargetID, Title: t.Title, URL: t.URL, Agent: b.agent[t.TargetID]}
	if !webURL(t.URL) {
		tab.Title, tab.URL = "", schemeOf(t.URL)
	}
	return tab
}

func schemeOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		return strings.ToLower(u.Scheme) + ":"
	}
	return "about:"
}

func webURL(raw string) bool {
	if raw == "" || raw == "about:blank" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https"))
}

func (b *instance) requireWeb(ctx context.Context, tab string) error {
	var out struct {
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if err := b.cdp.Call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": tab}, &out); err != nil {
		return noTab(err)
	}
	if !webURL(out.TargetInfo.URL) {
		return ErrNoTab
	}
	return nil
}

func (b *instance) do(ctx context.Context, a Action) (Result, error) {
	switch a.Op {
	case OpTabs:
		tabs, err := b.tabs(ctx)
		return Result{Tabs: tabs}, err
	case OpLogins:
		logins, err := b.logins(ctx)
		return Result{Logins: logins}, err
	case OpCalm:
		return Result{}, b.calm(ctx)
	case OpOpen:
		return b.open(ctx, a.URL)
	case OpClose:
		return Result{}, b.close(ctx, a.Tab)
	}
	if a.Op != OpNavigate {
		if err := b.requireWeb(ctx, a.Tab); err != nil {
			return Result{}, err
		}
	}
	session, err := b.attach(ctx, a.Tab, a.Op != OpNavigate)
	if err != nil {
		return Result{}, err
	}
	if a.Op == OpNavigate {
		err = b.navigate(ctx, a.Tab, session, a.URL)
	} else {
		var text string
		text, err = b.inPage(ctx, session, a)
		if err == nil && a.Op == OpSnapshot {
			return Result{Snapshot: text}, nil
		}
	}
	if err != nil {
		return Result{}, err
	}
	tab, err := b.info(ctx, a.Tab)
	return Result{Tab: &tab}, err
}

func (b *instance) inPage(ctx context.Context, session string, a Action) (text string, err error) {
	page, cancel := context.WithTimeout(ctx, b.pageWait)
	defer cancel()
	if a.Op == OpClick || a.Op == OpType || a.Op == OpPress {
		err = b.watchPage(page, session)
	}
	if err == nil {
		text, err = b.onPage(page, session, a)
	}
	if err != nil && page.Err() != nil && ctx.Err() == nil {
		if a.Op == OpSnapshot || a.Op == OpFront {
			return "", errPageSilent
		}
		return "", errActionSilent
	}
	return text, err
}

func (b *instance) onPage(page context.Context, session string, a Action) (text string, err error) {
	switch a.Op {
	case OpSnapshot:
		text, err = b.snapshot(page, a.Tab, session)
	case OpClick:
		err = b.click(page, a.Tab, session, a.Ref)
	case OpType:
		err = b.typeText(page, a.Tab, session, a.Ref, a.Text, a.Submit)
	case OpPress:
		err = b.front(page, a.Tab, session)
		if err == nil {
			err = b.press(page, a.Tab, session, a.Key)
			b.settle(page, session)
		}
	case OpFront:
		err = b.front(page, a.Tab, session)
	}
	return text, err
}

func (b *instance) tabs(ctx context.Context) ([]Tab, error) {
	var out struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	if err := b.cdp.Call(ctx, "", "Target.getTargets", nil, &out); err != nil {
		return nil, err
	}
	tabs := []Tab{}
	open := map[string]bool{}
	for _, t := range out.TargetInfos {
		if t.Type == "page" {
			tabs = append(tabs, b.tab(t))
			open[t.TargetID] = true
		}
	}
	b.prune(open)
	sort.Slice(tabs, func(i, j int) bool { return tabs[i].ID < tabs[j].ID })
	return tabs, nil
}

func (b *instance) info(ctx context.Context, tab string) (Tab, error) {
	var out struct {
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if err := b.cdp.Call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": tab}, &out); err != nil {
		return Tab{}, noTab(err)
	}
	return b.tab(out.TargetInfo), nil
}

func noTab(err error) error {
	var ce *cdpError
	if errors.As(err, &ce) && (strings.HasPrefix(ce.Message, "No target with given id") || strings.HasPrefix(ce.Message, "No session with given id")) {
		return ErrNoTab
	}
	return err
}

func goneContext(err error) bool {
	var ce *cdpError
	return errors.As(err, &ce) && (strings.HasPrefix(ce.Message, "Cannot find context with specified id") ||
		strings.HasPrefix(ce.Message, "Execution context was destroyed"))
}

func (b *instance) open(ctx context.Context, url string) (Result, error) {
	var out struct {
		TargetID string `json:"targetId"`
	}
	if err := b.cdp.Call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &out); err != nil {
		return Result{}, err
	}
	b.mu.Lock()
	b.agent[out.TargetID] = true
	b.mu.Unlock()
	session, err := b.attach(ctx, out.TargetID, false)
	if err != nil {
		return Result{}, err
	}
	if url != "about:blank" {
		if err := b.navigate(ctx, out.TargetID, session, url); err != nil {
			tab, _ := b.info(ctx, out.TargetID)
			return Result{Tab: &tab}, err
		}
	}
	tab, err := b.info(ctx, out.TargetID)
	return Result{Tab: &tab}, err
}

func (b *instance) attach(ctx context.Context, tab string, web bool) (string, error) {
	b.mu.Lock()
	s, ok := b.sessions[tab]
	b.mu.Unlock()
	if ok {
		return s, nil
	}
	var info struct {
		TargetInfo targetInfo `json:"targetInfo"`
	}
	if err := b.cdp.Call(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": tab}, &info); err != nil {
		return "", noTab(err)
	}
	if info.TargetInfo.Type != "page" || (web && !webURL(info.TargetInfo.URL)) {
		return "", ErrNoTab
	}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.cdp.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": tab, "flatten": true}, &out); err != nil {
		return "", noTab(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.sessions[tab]; ok {
		return s, nil
	}
	b.sessions[tab] = out.SessionID
	return out.SessionID, nil
}

func (b *instance) prune(open map[string]bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.sessions {
		if !open[id] {
			delete(b.sessions, id)
		}
	}
	for id := range b.worlds {
		if !open[id] {
			delete(b.worlds, id)
		}
	}
	for id := range b.inputs {
		if !open[id] {
			delete(b.inputs, id)
		}
	}
	for id := range b.agent {
		if !open[id] {
			delete(b.agent, id)
		}
	}
}

func (b *instance) forget(tab string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sessions, tab)
	delete(b.worlds, tab)
	delete(b.agent, tab)
	delete(b.inputs, tab)
}

func (b *instance) navigate(ctx context.Context, tab, session, url string) error {
	var out struct {
		ErrorText string `json:"errorText"`
	}
	answered, cancel := context.WithTimeout(ctx, b.navigateWait)
	defer cancel()
	if err := b.cdp.Call(answered, session, "Page.navigate", map[string]any{"url": url}, &out); err != nil {
		if answered.Err() != nil && ctx.Err() == nil {
			b.dropWorld(tab)
			b.stopLoading(ctx, session)
			return errSiteSilent
		}
		return noTab(err)
	}
	b.dropWorld(tab)
	if out.ErrorText != "" {
		b.settle(ctx, session)
		return fmt.Errorf("the page didn't load: %s", out.ErrorText)
	}
	b.waitLoad(ctx, session, loadWait)
	return nil
}

func (b *instance) stopLoading(ctx context.Context, session string) {
	ctx, cancel := context.WithTimeout(ctx, stopLoadingWait)
	defer cancel()
	_ = b.cdp.Call(ctx, session, "Page.stopLoading", nil, nil)
}

func (b *instance) dropWorld(tab string) {
	b.mu.Lock()
	delete(b.worlds, tab)
	b.mu.Unlock()
}

type evalResult struct {
	Result struct {
		Type  string          `json:"type"`
		Value json.RawMessage `json:"value"`
	} `json:"result"`
	ExceptionDetails *struct {
		Text      string `json:"text"`
		Exception *struct {
			Description string `json:"description"`
		} `json:"exception"`
	} `json:"exceptionDetails"`
}

func (b *instance) eval(ctx context.Context, session string, context int64, expr string) (json.RawMessage, error) {
	params := map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": false}
	if context != 0 {
		params["contextId"] = context
	}
	var out evalResult
	if err := b.cdp.Call(ctx, session, "Runtime.evaluate", params, &out); err != nil {
		return nil, err
	}
	if d := out.ExceptionDetails; d != nil {
		msg := d.Text
		if d.Exception != nil && d.Exception.Description != "" {
			msg = d.Exception.Description
		}
		return nil, fmt.Errorf("in the page: %s", msg)
	}
	return out.Result.Value, nil
}

func (b *instance) waitLoad(ctx context.Context, session string, max time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, max)
	defer cancel()
	for ctx.Err() == nil {
		v, err := b.eval(ctx, session, 0, "document.readyState")
		if err == nil && string(v) == `"complete"` {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (b *instance) settle(ctx context.Context, session string) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(settleWait):
	}
	b.waitLoad(ctx, session, loadWait)
}

func (b *instance) snapshot(ctx context.Context, tab, session string) (string, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := b.cdp.Call(ctx, session, "Page.getFrameTree", nil, &tree); err != nil {
		return "", noTab(err)
	}
	var world struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	if err := b.cdp.Call(ctx, session, "Page.createIsolatedWorld", map[string]any{
		"frameId": tree.FrameTree.Frame.ID, "worldName": "taskto",
	}, &world); err != nil {
		return "", err
	}
	v, err := b.eval(ctx, session, world.ExecutionContextID, snapshotJS)
	if err != nil {
		return "", err
	}
	var text *string
	if err := json.Unmarshal(v, &text); err != nil {
		return "", fmt.Errorf("the snapshot: %w", err)
	}
	if text == nil {
		return "", ErrNoTab
	}
	b.mu.Lock()
	b.worlds[tab] = world.ExecutionContextID
	b.mu.Unlock()
	return cutText(*text, maxSnapshot), nil
}

func (b *instance) inWorld(ctx context.Context, tab, session, expr string) (json.RawMessage, error) {
	b.mu.Lock()
	world, ok := b.worlds[tab]
	b.mu.Unlock()
	if !ok {
		return nil, ErrStaleRef
	}
	v, err := b.eval(ctx, session, world, expr)
	if goneContext(err) {
		b.dropWorld(tab)
		return nil, ErrStaleRef
	}
	return v, err
}

func (b *instance) front(ctx context.Context, tab, session string) error {
	if b.kind != Personal {
		return nil
	}
	if err := b.cdp.Call(ctx, "", "Target.activateTarget", map[string]any{"targetId": tab}, nil); err != nil {
		return noTab(err)
	}
	return b.cdp.Call(ctx, session, "Page.bringToFront", nil, nil)
}

func (b *instance) click(ctx context.Context, tab, session, ref string) error {
	if err := b.front(ctx, tab, session); err != nil {
		return err
	}
	v, err := b.inWorld(ctx, tab, session, "__taskto.rect("+quote(ref)+")")
	if err != nil {
		return err
	}
	var at *struct{ X, Y float64 }
	if err := json.Unmarshal(v, &at); err != nil || at == nil {
		return ErrStaleRef
	}
	release := map[string]any{"type": "mouseReleased", "x": at.X, "y": at.Y, "button": "left", "buttons": 0, "clickCount": 1}
	for i, ev := range []map[string]any{
		{"type": "mouseMoved", "x": at.X, "y": at.Y},
		{"type": "mousePressed", "x": at.X, "y": at.Y, "button": "left", "buttons": 1, "clickCount": 1},
		release,
	} {
		if err := b.input(ctx, tab, session, "Input.dispatchMouseEvent", ev); err != nil {
			var unanswered *unansweredError
			if i == 2 || (i == 1 && errors.As(err, &unanswered)) {
				b.releaseMouse(tab, session, release)
			}
			return err
		}
	}
	b.dropWorldIfNavigated(ctx, tab, session)
	return nil
}

func (b *instance) releaseMouse(tab, session string, release map[string]any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(context.Background()), mouseReleaseWait)
	defer cancel()
	_ = b.input(ctx, tab, session, "Input.dispatchMouseEvent", release)
}

func (b *instance) dropWorldIfNavigated(ctx context.Context, tab, session string) {
	b.settle(ctx, session)
	if _, err := b.inWorld(ctx, tab, session, "1"); errors.Is(err, ErrStaleRef) {
		b.dropWorld(tab)
	}
}

func (b *instance) typeText(ctx context.Context, tab, session, ref, text string, submit bool) error {
	if err := b.front(ctx, tab, session); err != nil {
		return err
	}
	v, err := b.inWorld(ctx, tab, session, "__taskto.focus("+quote(ref)+")")
	if err != nil {
		return err
	}
	if string(v) != "true" {
		return ErrStaleRef
	}
	if text != "" {
		if err := b.input(ctx, tab, session, "Input.insertText", map[string]any{"text": text}); err != nil {
			return err
		}
	}
	if submit {
		if err := b.press(ctx, tab, session, "Enter"); err != nil {
			return err
		}
	}
	b.dropWorldIfNavigated(ctx, tab, session)
	return nil
}

type keyStroke struct {
	code string
	vk   int
	text string
}

var keys = map[string]keyStroke{
	"Enter":      {"Enter", 13, "\r"},
	"Tab":        {"Tab", 9, ""},
	"Escape":     {"Escape", 27, ""},
	"Backspace":  {"Backspace", 8, ""},
	"Delete":     {"Delete", 46, ""},
	"ArrowUp":    {"ArrowUp", 38, ""},
	"ArrowDown":  {"ArrowDown", 40, ""},
	"ArrowLeft":  {"ArrowLeft", 37, ""},
	"ArrowRight": {"ArrowRight", 39, ""},
	"PageUp":     {"PageUp", 33, ""},
	"PageDown":   {"PageDown", 34, ""},
	"Home":       {"Home", 36, ""},
	"End":        {"End", 35, ""},
	"Space":      {"Space", 32, " "},
}

func keyNames() string {
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func (b *instance) press(ctx context.Context, tab, session, name string) error {
	k := keys[name]
	domKey := name
	if name == "Space" {
		domKey = " "
	}
	down := map[string]any{"type": "rawKeyDown", "key": domKey, "code": k.code, "windowsVirtualKeyCode": k.vk}
	if k.text != "" {
		down["type"], down["text"] = "keyDown", k.text
	}
	up := map[string]any{"type": "keyUp", "key": domKey, "code": k.code, "windowsVirtualKeyCode": k.vk}
	for _, ev := range []map[string]any{down, up} {
		if err := b.input(ctx, tab, session, "Input.dispatchKeyEvent", ev); err != nil {
			return err
		}
	}
	return nil
}

func (b *instance) close(ctx context.Context, tab string) error {
	b.mu.Lock()
	mine := b.agent[tab]
	b.mu.Unlock()
	if !mine {
		if _, err := b.info(ctx, tab); err != nil {
			return err
		}
		return ErrNotAgentTab
	}
	if err := b.end(ctx, tab); !errors.Is(err, errTabStays) {
		return err
	}
	return nil
}

func (b *instance) end(ctx context.Context, tab string) error {
	if b.kind == Personal {
		tabs, err := b.tabs(ctx)
		if err != nil {
			return err
		}
		if len(tabs) == 1 && tabs[0].ID == tab {
			if err := b.cdp.Call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, nil); err != nil {
				return err
			}
		}
	}
	if err := b.cdp.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": tab}, nil); err != nil {
		return noTab(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := b.info(ctx, tab); errors.Is(err, ErrNoTab) {
			b.forget(tab)
			return nil
		}
		select {
		case <-ctx.Done():
			return errTabStays
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errTabStays
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const more = "\n… (cut: the page goes on)"
	s = s[:n-len(more)]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + more
}
