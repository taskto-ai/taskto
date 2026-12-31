package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/cliowner"
)

var nodeCallTimeout = 45 * time.Second

const (
	nodeWireLimit   = 4 << 20
	nodeMaxTabs     = 64
	nodeMaxURL      = 8 << 10
	nodeMaxTitle    = 500
	nodeMaxSnapshot = maxSnapshot + 1<<10
)

var (
	ErrNodeOffline     = errors.New("the user's computer did not answer")
	ErrNodePaused      = errors.New("the user's computer is paused: they resume it there")
	ErrNodeUnsafe      = errors.New("the user's computer starts nothing new: its account can act as an administrator, or that could not be checked")
	ErrNodeFailed      = errors.New("the browser on the user's computer failed")
	ErrNodeUnavailable = errors.New("this browser isn't available on the user's computer")
)

type Withdrawn struct {
	Err  error
	Sent bool
}

func (w *Withdrawn) Error() string { return w.Err.Error() }

func (w *Withdrawn) Unwrap() error { return w.Err }

type NodeRemote struct {
	http *http.Client
	own  Own
}

func NewRemoteWith(client *http.Client) *NodeRemote {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &NodeRemote{http: &c}
}

func (c *NodeRemote) WithOwn(own Own) *NodeRemote {
	c.own = own
	return c
}

var nodeKeys = map[string]bool{
	"personal": true, "testing": true, "available": true, "running": true, "live": true, "routed": true,
	"stops_at": true, "tabs": true, "reason": true, "detail": true, "id": true, "title": true, "url": true, "agent": true,
	"tab": true, "snapshot": true, "error": true, "code": true, "logins": true,
}

func checkNodeKeys(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func(depth int) bool
	walk = func(depth int) bool {
		tok, err := dec.Token()
		if err != nil || depth > 8 {
			return false
		}
		switch tok {
		case nil:
			return false
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				key, ok := k.(string)
				if err != nil || !ok || !nodeKeys[key] || seen[key] || !walk(depth+1) {
					return false
				}
				seen[key] = true
			}
			_, err = dec.Token()
			return err == nil
		case json.Delim('['):
			for dec.More() {
				if !walk(depth + 1) {
					return false
				}
			}
			_, err = dec.Token()
			return err == nil
		}
		return true
	}
	return walk(0)
}

func decodeNodeReply(data []byte, v any) error {
	if !checkNodeKeys(data) {
		return ErrNodeFailed
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return ErrNodeFailed
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ErrNodeFailed
	}
	return nil
}

var nodeErrors = map[string]struct {
	status int
	err    error
}{
	"closed": {http.StatusConflict, ErrClosed}, "unavailable": {http.StatusConflict, ErrNodeUnavailable},
	"busy": {http.StatusConflict, ErrBusy}, "not_running": {http.StatusConflict, ErrNotRunning},
	"too_many_live": {http.StatusConflict, ErrTooManyLive}, "no_tab": {http.StatusConflict, ErrNoTab},
	"stale_ref": {http.StatusConflict, ErrStaleRef}, "not_agent_tab": {http.StatusConflict, ErrNotAgentTab},
	"paused": {http.StatusConflict, ErrNodePaused}, "unsafe_account": {http.StatusConflict, ErrNodeUnsafe},
	"own_server": {http.StatusConflict, ErrOwnServer},
	"invalid":    {http.StatusBadRequest, &BadAction{"the computer refused the request"}}, "failed": {http.StatusInternalServerError, ErrNodeFailed},
}

func nodeError(status int, data []byte) error {
	var e struct {
		Error *string `json:"error"`
		Code  *string `json:"code"`
	}
	if decodeNodeReply(data, &e) != nil || e.Error == nil || e.Code == nil {
		return ErrNodeFailed
	}
	if known, ok := nodeErrors[*e.Code]; ok && known.status == status {
		return known.err
	}
	return ErrNodeFailed
}

func (c *NodeRemote) call(ctx context.Context, method, path string, in any, want int, out any) error {
	cctx, cancel := context.WithTimeout(ctx, nodeCallTimeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(cctx, method, "http://node"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodGet {
		req.Header.Set(acceptDetailHeader, "1")
	}
	setOwnHeader(req, c.own)
	res, err := c.http.Do(req)
	if err != nil {
		return c.transportError(ctx, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, nodeWireLimit+1))
	if err != nil {
		return c.transportError(ctx, err)
	}
	switch {
	case res.StatusCode >= 400 && len(data) <= nodeWireLimit:
		return nodeError(res.StatusCode, data)
	case len(data) > nodeWireLimit || res.StatusCode != want || (out == nil && len(data) != 0):
		return ErrNodeFailed
	case out == nil:
		return nil
	}
	return decodeNodeReply(data, out)
}

func (c *NodeRemote) transportError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, new(*Withdrawn)):
		return err
	}
	return ErrNodeOffline
}

func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}

func cleanTab(t Tab) (Tab, bool) {
	if !tabPattern.MatchString(t.ID) {
		return Tab{}, false
	}
	t.Title, t.URL = cleanText(t.Title, nodeMaxTitle), cleanText(t.URL, nodeMaxURL)
	if !webURL(t.URL) {
		t.Title, t.URL = "", schemeOf(t.URL)
	}
	return t, true
}

func cleanTabs(tabs []Tab) ([]Tab, bool) {
	if len(tabs) > nodeMaxTabs {
		return nil, false
	}
	seen := map[string]bool{}
	out := make([]Tab, 0, len(tabs))
	for _, t := range tabs {
		t, ok := cleanTab(t)
		if !ok || seen[t.ID] {
			return nil, false
		}
		seen[t.ID] = true
		out = append(out, t)
	}
	return out, true
}

func (c *NodeRemote) Status(ctx context.Context, a cliowner.Account) (map[Kind]State, error) {
	var raw map[Kind]*State
	if err := c.call(ctx, http.MethodGet, userPath(a.User, ""), nil, http.StatusOK, &raw); err != nil {
		return nil, err
	}
	out := map[Kind]State{}
	for _, kind := range []Kind{Personal, Testing} {
		st := raw[kind]
		if st == nil {
			return nil, ErrNodeFailed
		}
		tabs, ok := cleanTabs(st.Tabs)
		if !ok || (st.Reason != "" && (st.Available || (st.Reason != "no_chrome" && st.Reason != "no_display"))) {
			return nil, ErrNodeFailed
		}
		if st.Detail != "" && (st.Reason != "no_chrome" || !ValidChromeDetail(st.Detail)) {
			return nil, ErrNodeFailed
		}
		out[kind] = State{Available: st.Available, Running: st.Running, StopsAt: st.StopsAt, Tabs: tabs, Reason: st.Reason, Detail: st.Detail}
	}
	if len(raw) != len(out) {
		return nil, ErrNodeFailed
	}
	return out, nil
}

func (c *NodeRemote) unavailable(ctx context.Context, a cliowner.Account, kind Kind, err error) error {
	if !errors.Is(err, ErrNodeUnavailable) {
		return err
	}
	st, serr := c.Status(ctx, a)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case serr == nil && st[kind].Reason == "no_display":
		return ErrNoDisplay
	}
	return err
}

func noRoute(opts []StartOption) error {
	want, err := routeOf(opts)
	if err == nil && want != nil {
		err = ErrRouteUnavailable
	}
	return err
}

func (c *NodeRemote) Start(ctx context.Context, a cliowner.Account, kind Kind, opts ...StartOption) error {
	if err := noRoute(opts); err != nil {
		return err
	}
	err := c.call(ctx, http.MethodPost, userPath(a.User, "/start"), map[string]Kind{"browser": kind}, http.StatusNoContent, nil)
	return c.unavailable(ctx, a, kind, err)
}

func (c *NodeRemote) Stop(ctx context.Context, a cliowner.Account, kind Kind) error {
	return c.call(ctx, http.MethodPost, userPath(a.User, "/stop"), map[string]Kind{"browser": kind}, http.StatusNoContent, nil)
}

func (c *NodeRemote) Do(ctx context.Context, a cliowner.Account, act Action, opts ...StartOption) (Result, error) {
	if err := noRoute(opts); err != nil {
		return Result{}, err
	}
	var res nodeResult
	if err := c.call(ctx, http.MethodPost, userPath(a.User, "/do"), act, http.StatusOK, &res); err != nil {
		return Result{}, c.unavailable(ctx, a, act.Browser, err)
	}
	return checkNodeResult(act, res)
}

type nodeResult struct {
	Tabs     []Tab    `json:"tabs"`
	Tab      *Tab     `json:"tab"`
	Snapshot *string  `json:"snapshot"`
	Logins   []string `json:"logins"`
}

func checkNodeResult(act Action, res nodeResult) (Result, error) {
	tabOp := act.Op != OpTabs && act.Op != OpSnapshot && act.Op != OpClose && act.Op != OpLogins
	if (res.Tab != nil) != tabOp || (res.Tabs != nil && act.Op != OpTabs) || (res.Snapshot != nil && (act.Op != OpSnapshot || len(*res.Snapshot) > nodeMaxSnapshot)) || (res.Logins != nil && act.Op != OpLogins) || !validLogins(res.Logins) {
		return Result{}, ErrNodeFailed
	}
	out := Result{Logins: res.Logins}
	if res.Snapshot != nil {
		out.Snapshot = *res.Snapshot
	}
	if res.Tab != nil {
		tab, ok := cleanTab(*res.Tab)
		if !ok || (act.Op != OpOpen && tab.ID != act.Tab) {
			return Result{}, ErrNodeFailed
		}
		out.Tab = &tab
	}
	if act.Op == OpTabs {
		var ok bool
		if out.Tabs, ok = cleanTabs(res.Tabs); !ok {
			return Result{}, ErrNodeFailed
		}
	}
	return out, nil
}

func (c *NodeRemote) Availability(context.Context) map[Kind]bool {
	return map[Kind]bool{Personal: false, Testing: false}
}

func (c *NodeRemote) RouteUID(context.Context, cliowner.Account) (int, error) {
	return 0, ErrRouteUnavailable
}

func (c *NodeRemote) OpenLive(context.Context, cliowner.Account, ...StartOption) (io.ReadWriteCloser, error) {
	return nil, ErrNoLiveView
}

func (c *NodeRemote) Forget(context.Context, cliowner.Account) error { return nil }
