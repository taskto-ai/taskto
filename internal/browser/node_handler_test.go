package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const nodePinIdentity = "0123456789abcdef0123456789abcdef"

type nodeFake struct {
	mu       sync.Mutex
	calls    []string
	accounts []cliowner.Account
	status   map[Kind]State
	err      error
	doStart  chan struct{}
	doEnded  chan error
	tabs     []Tab
}

func (f *nodeFake) record(name string, a cliowner.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	f.accounts = append(f.accounts, a)
}

func (f *nodeFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *nodeFake) Availability(context.Context) map[Kind]bool {
	f.record("availability", cliowner.Account{})
	return map[Kind]bool{}
}

func (f *nodeFake) Status(_ context.Context, a cliowner.Account) (map[Kind]State, error) {
	f.record("status", a)
	return f.status, f.err
}

func (f *nodeFake) Start(_ context.Context, a cliowner.Account, kind Kind, _ ...StartOption) error {
	f.record("start "+string(kind), a)
	return f.err
}

func (f *nodeFake) Stop(_ context.Context, a cliowner.Account, kind Kind) error {
	f.record("stop "+string(kind), a)
	return f.err
}

func (f *nodeFake) Do(ctx context.Context, a cliowner.Account, act Action, _ ...StartOption) (Result, error) {
	f.record("do "+string(act.Op), a)
	if f.doStart != nil {
		close(f.doStart)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
		f.doEnded <- ctx.Err()
		return Result{}, ctx.Err()
	}
	if f.tabs != nil {
		return Result{Tabs: f.tabs}, f.err
	}
	return Result{Tabs: []Tab{}}, f.err
}

func (f *nodeFake) RouteUID(context.Context, cliowner.Account) (int, error) {
	return 0, ErrRouteUnavailable
}

func (f *nodeFake) OpenLive(context.Context, cliowner.Account, ...StartOption) (io.ReadWriteCloser, error) {
	f.record("live", cliowner.Account{})
	return nil, errors.New("no live view")
}

func (f *nodeFake) Forget(context.Context, cliowner.Account) error {
	f.record("forget", cliowner.Account{})
	return nil
}

func nodeServer(t *testing.T, f *nodeFake, reason func(context.Context, Kind) string, opts ...NodeOption) *httptest.Server {
	t.Helper()
	h, err := NewNodeHandler(f, cliowner.Account{User: 7, Identity: nodePinIdentity}, reason, opts...)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func nodeCall(t *testing.T, srv *httptest.Server, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if headers == nil {
		headers = map[string]string{identityHeader: nodePinIdentity}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func TestNodeBrowserRoutesAreClosed(t *testing.T) {
	f := &nodeFake{}
	srv := nodeServer(t, f, nil)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/browser/available"},
		{"GET", "/browser/users/7/live"},
		{"POST", "/browser/users/7/live"},
		{"POST", "/browser/users/7/forget"},
		{"GET", "/browser/users/7/other"},
		{"GET", "/browser/users/7/do"},
		{"GET", "/browser/users/7/start"},
		{"GET", "/browser/users/7/stop"},
		{"POST", "/browser/users/7"},
		{"DELETE", "/browser/users/7"},
		{"GET", "/browser/users"},
		{"GET", "/browser"},
		{"GET", "/health"},
		{"HEAD", "/browser/users/7"},
		{"HEAD", "/browser/users/7/start"},
		{"HEAD", "/browser/users/7/do"},
		{"PUT", "/browser/users/7/do"},
		{"PATCH", "/browser/users/7"},
		{"OPTIONS", "/browser/users/7"},
	} {
		status, _ := nodeCall(t, srv, tc.method, tc.path, "{}", nil)
		if status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: status %d", tc.method, tc.path, status)
		}
	}
	if n := f.count(); n != 0 {
		t.Fatalf("%d calls: %v", n, f.calls)
	}
}

func TestNodeBrowserNeedsThePairedUserAndIdentity(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{}}
	srv := nodeServer(t, f, nil)
	other := strings.Repeat("f", 32)
	for name, tc := range map[string]struct {
		path    string
		headers map[string]string
	}{
		"another user":           {"/browser/users/8", map[string]string{identityHeader: nodePinIdentity}},
		"not a number":           {"/browser/users/seven", map[string]string{identityHeader: nodePinIdentity}},
		"zero":                   {"/browser/users/0", map[string]string{identityHeader: nodePinIdentity}},
		"another identity":       {"/browser/users/7", map[string]string{identityHeader: other}},
		"no identity":            {"/browser/users/7", map[string]string{"X-Other": "x"}},
		"the identity in a case": {"/browser/users/7", map[string]string{identityHeader: strings.ToUpper(nodePinIdentity)}},
	} {
		status, body := nodeCall(t, srv, "GET", tc.path, "", tc.headers)
		if status != http.StatusNotFound || !strings.Contains(body, `"invalid account"`) {
			t.Errorf("%s: %d %s", name, status, body)
		}
		status, _ = nodeCall(t, srv, "POST", tc.path+"/start", `{"browser":"personal"}`, tc.headers)
		if status != http.StatusNotFound {
			t.Errorf("%s start: %d", name, status)
		}
		status, _ = nodeCall(t, srv, "POST", tc.path+"/do", `{"op":"tabs","browser":"testing"}`, tc.headers)
		if status != http.StatusNotFound {
			t.Errorf("%s do: %d", name, status)
		}
	}
	if n := f.count(); n != 0 {
		t.Fatalf("%d calls: %v", n, f.calls)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/browser/users/7", nil)
	req.Header.Add(identityHeader, nodePinIdentity)
	req.Header.Add(identityHeader, other)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound || f.count() != 0 {
		t.Fatalf("two identities: %d, %d calls", res.StatusCode, f.count())
	}
	if status, _ := nodeCall(t, srv, "GET", "/browser/users/7", "", nil); status != http.StatusOK || f.count() != 1 {
		t.Fatalf("the paired account: %d, %d calls", status, f.count())
	}
}

func TestNodeBrowserCallsTheManagerWithThePinnedAccount(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{}}
	srv := nodeServer(t, f, nil)
	headers := map[string]string{identityHeader: nodePinIdentity, bootHeader: "boot", installationHeader: "installation"}
	nodeCall(t, srv, "GET", "/browser/users/7", "", headers)
	nodeCall(t, srv, "POST", "/browser/users/7/start", `{"browser":"personal"}`, headers)
	nodeCall(t, srv, "POST", "/browser/users/7/stop", `{"browser":"testing"}`, headers)
	nodeCall(t, srv, "POST", "/browser/users/7/do", `{"op":"tabs","browser":"testing"}`, headers)
	want := cliowner.Account{User: 7, Identity: nodePinIdentity}
	if len(f.accounts) != 4 {
		t.Fatalf("calls %v", f.calls)
	}
	for i, a := range f.accounts {
		if a != want {
			t.Errorf("%s: account %+v", f.calls[i], a)
		}
	}
}

func TestNodeBrowserBodiesAreStrict(t *testing.T) {
	f := &nodeFake{}
	srv := nodeServer(t, f, nil)
	big := `{"op":"navigate","browser":"testing","url":"https://example.com/` + strings.Repeat("a", 1<<20) + `"}`
	for name, tc := range map[string]struct{ path, body string }{
		"unknown field":       {"start", `{"browser":"personal","allow_lan":true}`},
		"unknown do field":    {"do", `{"op":"tabs","browser":"testing","allow_lan":true}`},
		"trailing value":      {"start", `{"browser":"personal"}{"browser":"testing"}`},
		"trailing bytes":      {"start", `{"browser":"personal"} x`},
		"no body":             {"start", ``},
		"not an object":       {"stop", `["personal"]`},
		"unknown browser":     {"start", `{"browser":"other"}`},
		"missing browser":     {"stop", `{}`},
		"oversized":           {"do", big},
		"padded past the cap": {"start", `{"browser":"personal"}` + strings.Repeat(" ", 1<<20)},
		"unknown operation":   {"do", `{"op":"eval","browser":"testing"}`},
		"open without a url":  {"do", `{"op":"open","browser":"testing"}`},
	} {
		status, body := nodeCall(t, srv, "POST", "/browser/users/7/"+tc.path, tc.body, nil)
		if status != http.StatusBadRequest || !strings.Contains(body, `"code":"invalid"`) || strings.Contains(body, "eval") {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	if n := f.count(); n != 0 {
		t.Fatalf("%d calls: %v", n, f.calls)
	}
}

func TestServerCannotLiftTheFilter(t *testing.T) {
	f := &nodeFake{}
	srv := nodeServer(t, f, nil)
	status, _ := nodeCall(t, srv, "POST", "/browser/users/7/start", `{"browser":"personal","allow_lan":true}`, nil)
	if status != http.StatusBadRequest || f.count() != 0 {
		t.Fatalf("%d, %d calls", status, f.count())
	}
}

func TestNodeBrowserErrorCodesAreClosed(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrBusy, 409, "busy"},
		{ErrUnavailable, 409, "unavailable"},
		{ErrNotRunning, 409, "not_running"},
		{ErrNoTab, 409, "no_tab"},
		{ErrStaleRef, 409, "stale_ref"},
		{ErrNotAgentTab, 409, "not_agent_tab"},
		{ErrClosed, 409, "closed"},
		{ErrTooManyLive, 409, "too_many_live"},
		{fmt.Errorf("click: %w", ErrStaleRef), 409, "stale_ref"},
		{badf("bad"), 400, "invalid"},
		{ErrAccountClosing, 500, "failed"},
		{cliowner.ErrAuthorityLost, 500, "failed"},
		{errors.New("open /home/person/.config/secret-profile: permission denied"), 500, "failed"},
	} {
		f := &nodeFake{err: tc.err}
		srv := nodeServer(t, f, nil)
		status, body := nodeCall(t, srv, "POST", "/browser/users/7/start", `{"browser":"testing"}`, nil)
		var reply map[string]string
		if err := json.Unmarshal([]byte(body), &reply); err != nil || len(reply) != 2 {
			t.Fatalf("%v: %s", tc.err, body)
		}
		if status != tc.status || reply["code"] != tc.code {
			t.Errorf("%v: %d %s", tc.err, status, body)
		}
		if strings.Contains(body, "secret-profile") || strings.Contains(body, "/home") {
			t.Errorf("%v: the reply carries the node's own text: %s", tc.err, body)
		}
	}
}

func TestNodeBrowserRefusalsSayOnlyTheirFixedText(t *testing.T) {
	f := &nodeFake{}
	srv := nodeServer(t, f, nil)
	for name, tc := range map[string]struct{ path, body, want string }{
		"a refused action":  {"do", `{"op":"eval","browser":"testing"}`, `{"code":"invalid","error":"invalid request"}`},
		"a refused body":    {"start", `{"browser":"personal","x":1}`, `{"code":"invalid","error":"invalid body"}`},
		"a refused browser": {"start", `{"browser":"other"}`, `{"code":"invalid","error":"invalid browser"}`},
	} {
		status, body := nodeCall(t, srv, "POST", "/browser/users/7/"+tc.path, tc.body, nil)
		if status != http.StatusBadRequest || strings.TrimSpace(body) != tc.want {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	status, body := nodeCall(t, srv, "GET", "/browser/users/8", "", nil)
	if status != http.StatusNotFound || strings.TrimSpace(body) != `{"code":"invalid","error":"invalid account"}` {
		t.Errorf("another account: %d %s", status, body)
	}
	f.err = errors.New("open /home/person/profile: denied")
	status, body = nodeCall(t, srv, "POST", "/browser/users/7/start", `{"browser":"testing"}`, nil)
	if status != http.StatusInternalServerError || strings.TrimSpace(body) != `{"code":"failed","error":"the browser failed"}` {
		t.Errorf("an unknown failure: %d %s", status, body)
	}
	f.err = ErrBusy
	status, body = nodeCall(t, srv, "POST", "/browser/users/7/start", `{"browser":"testing"}`, nil)
	if status != http.StatusConflict || !strings.Contains(body, `"code":"busy"`) {
		t.Errorf("a worker code: %d %s", status, body)
	}
}

func TestNodeBrowserNeverReportsALiveView(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{Personal: {Available: true, Running: true, Live: true}}}
	srv := nodeServer(t, f, nil)
	_, body := nodeCall(t, srv, "GET", "/browser/users/7", "", nil)
	var got map[Kind]State
	if err := json.Unmarshal([]byte(body), &got); err != nil || !got[Personal].Running || got[Personal].Live {
		t.Fatalf("%s: %v", body, err)
	}
}

func TestNodeBrowserStatusGivesAClosedReason(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{Personal: {}, Testing: {Available: true}}}
	reasons := map[Kind]string{Personal: "no_display", Testing: "no_chrome"}
	srv := nodeServer(t, f, func(_ context.Context, k Kind) string { return reasons[k] })
	_, body := nodeCall(t, srv, "GET", "/browser/users/7", "", nil)
	var got map[Kind]State
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got[Personal].Reason != "no_display" || got[Testing].Reason != "" {
		t.Fatalf("%s", body)
	}
	reasons[Personal] = "/home/person: not found"
	_, body = nodeCall(t, srv, "GET", "/browser/users/7", "", nil)
	if strings.Contains(body, "/home") || strings.Contains(body, "reason") {
		t.Fatalf("a reason outside the closed list: %s", body)
	}
}

func TestNodeBrowserStatusSendsNoDetailToAServerThatDidNotAskForOne(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{Personal: {}, Testing: {}}}
	srv := nodeServer(t, f, func(context.Context, Kind) string { return "no_chrome" }, WithChromeDetail(func(context.Context, Kind) string { return ChromeWritable }))
	for name, headers := range map[string]map[string]string{
		"no header":      nil,
		"another value":  {identityHeader: nodePinIdentity, acceptDetailHeader: "0"},
		"an empty value": {identityHeader: nodePinIdentity, acceptDetailHeader: ""},
	} {
		_, body := nodeCall(t, srv, "GET", "/browser/users/7", "", headers)
		if !strings.Contains(body, `"reason":"no_chrome"`) || strings.Contains(body, "detail") {
			t.Errorf("%s: %s", name, body)
		}
	}
}

func TestNodeBrowserStatusKeepsOnlyAClosedChromeDetailAndOnlyForNoChrome(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{Personal: {}, Testing: {}}}
	reasons := map[Kind]string{Personal: "no_chrome", Testing: "no_display"}
	details := map[Kind]string{Personal: ChromeWritable, Testing: ChromeWritable}
	srv := nodeServer(t, f, func(_ context.Context, k Kind) string { return reasons[k] }, WithChromeDetail(func(_ context.Context, k Kind) string { return details[k] }))
	read := func() map[Kind]State {
		_, body := nodeCall(t, srv, "GET", "/browser/users/7", "", map[string]string{identityHeader: nodePinIdentity, acceptDetailHeader: "1"})
		var got map[Kind]State
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return got
	}
	got := read()
	if got[Personal].Reason != "no_chrome" || got[Personal].Detail != ChromeWritable {
		t.Errorf("the detail of no_chrome: %+v", got[Personal])
	}
	if got[Testing].Reason != "no_display" || got[Testing].Detail != "" {
		t.Errorf("a detail beside another reason: %+v", got[Testing])
	}
	details[Personal] = "/home/person/chromium: not found"
	if got := read(); got[Personal].Reason != "no_chrome" || got[Personal].Detail != "" {
		t.Errorf("a detail outside the closed list: %+v", got[Personal])
	}
	f.status[Personal] = State{Available: true, Detail: ChromeWritable}
	details[Personal] = ChromeWritable
	if got := read(); got[Personal].Detail != "" || got[Personal].Reason != "" {
		t.Errorf("a detail the node's manager supplied or on an available browser: %+v", got[Personal])
	}
}

func TestNodeBrowserRequestContextReachesTheManager(t *testing.T) {
	f := &nodeFake{doStart: make(chan struct{}), doEnded: make(chan error, 1)}
	srv := nodeServer(t, f, nil)
	ctx, cancel := context.WithCancel(t.Context())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/browser/users/7/do", bytes.NewReader([]byte(`{"op":"tabs","browser":"testing"}`)))
	req.Header.Set(identityHeader, nodePinIdentity)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	<-f.doStart
	cancel()
	select {
	case err := <-f.doEnded:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the manager's call did not end when the request was cancelled")
	}
	<-done
}

func TestNodeBrowserStatusReasonSeesTheRequestContext(t *testing.T) {
	f := &nodeFake{status: map[Kind]State{Personal: {}}}
	seen := make(chan context.Context, 1)
	h, err := NewNodeHandler(f, cliowner.Account{User: 7, Identity: nodePinIdentity}, func(ctx context.Context, _ Kind) string {
		seen <- ctx
		return "no_display"
	})
	if err != nil {
		t.Fatal(err)
	}
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "request"))
	cancel()
	req := httptest.NewRequest("GET", "/browser/users/7", nil).WithContext(ctx)
	req.Header.Set(identityHeader, nodePinIdentity)
	h.ServeHTTP(httptest.NewRecorder(), req)
	got := <-seen
	if got.Value(key{}) != "request" || got.Err() == nil {
		t.Fatalf("the reason was not given the request's context: %v", got)
	}
}

func TestNodeBrowserNeedsAPinAndABrowser(t *testing.T) {
	if _, err := NewNodeHandler(&nodeFake{}, cliowner.Account{}, nil); err == nil {
		t.Error("an empty pin")
	}
	if _, err := NewNodeHandler(&nodeFake{}, cliowner.Account{User: 7, Identity: "short"}, nil); err == nil {
		t.Error("a short identity")
	}
	if _, err := NewNodeHandler(nil, cliowner.Account{User: 7, Identity: nodePinIdentity}, nil); err == nil {
		t.Error("no browser")
	}
}

func TestNodeBrowserCapsTheTabsItReports(t *testing.T) {
	for _, n := range []int{0, 1, nodeMaxTabs, nodeMaxTabs + 1, 200} {
		tabs := make([]Tab, n)
		for i := range tabs {
			tabs[i] = Tab{ID: fmt.Sprintf("t%d", i), Title: "page", URL: "https://example.test/", Agent: i >= n-3 && n > nodeMaxTabs}
		}
		f := &nodeFake{tabs: tabs, status: map[Kind]State{Personal: {Available: true, Running: true, Tabs: tabs}}}
		srv := nodeServer(t, f, nil)
		want := min(n, nodeMaxTabs)
		_, body := nodeCall(t, srv, "GET", "/browser/users/7", "", nil)
		var states map[Kind]State
		if err := json.Unmarshal([]byte(body), &states); err != nil || len(states[Personal].Tabs) != want {
			t.Fatalf("%d tabs: status holds %d: %v", n, len(states[Personal].Tabs), err)
		}
		_, body = nodeCall(t, srv, "POST", "/browser/users/7/do", `{"op":"tabs","browser":"personal"}`, nil)
		var res Result
		if err := json.Unmarshal([]byte(body), &res); err != nil || len(res.Tabs) != want {
			t.Fatalf("%d tabs: tabs holds %d: %v", n, len(res.Tabs), err)
		}
		ids := func(tabs []Tab) []string {
			out := make([]string, len(tabs))
			for i, tab := range tabs {
				out[i] = tab.ID
			}
			return out
		}
		if !slices.Equal(ids(states[Personal].Tabs), ids(res.Tabs)) {
			t.Errorf("%d tabs: status and tabs disagree: %v and %v", n, ids(states[Personal].Tabs), ids(res.Tabs))
		}
		if n > nodeMaxTabs {
			for _, id := range []string{fmt.Sprintf("t%d", n-1), fmt.Sprintf("t%d", n-2), fmt.Sprintf("t%d", n-3)} {
				for where, tabs := range map[string][]Tab{"status": states[Personal].Tabs, "tabs": res.Tabs} {
					if !slices.ContainsFunc(tabs, func(tab Tab) bool { return tab.ID == id }) {
						t.Errorf("%d tabs: the agent's tab %s was cut from the %s", n, id, where)
					}
				}
			}
			for where, tabs := range map[string][]Tab{"status": states[Personal].Tabs, "tabs": res.Tabs} {
				if tabs[3].ID != "t0" {
					t.Errorf("%d tabs: the %s order is not kept: %v", n, where, tabs[3].ID)
				}
			}
		}
	}
}
