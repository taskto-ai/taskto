package nodes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type relayCallSeen struct {
	token    string
	approval string
	message  string
}

type fakePoster struct {
	mu    sync.Mutex
	calls []relayCallSeen
	reply func(ctx context.Context, n int) (RelayReply, error)
}

func (f *fakePoster) PostMCP(ctx context.Context, token, approval string, message []byte) (RelayReply, error) {
	f.mu.Lock()
	f.calls = append(f.calls, relayCallSeen{token, approval, string(message)})
	n := len(f.calls)
	f.mu.Unlock()
	if f.reply == nil {
		return RelayReply{Status: 200, Body: []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)}, nil
	}
	return f.reply(ctx, n)
}

func (f *fakePoster) seen() []relayCallSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]relayCallSeen(nil), f.calls...)
}

func (f *fakePoster) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

var relayServerToken = strings.Join([]string{"ttn1", "server-turn-token-for-tests-0123456789"}, ".")

func newTestRelay(t *testing.T) (*ToolRelay, *fakePoster) {
	t.Helper()
	r, err := NewToolRelay()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	p := &fakePoster{}
	r.Use(p)
	return r, p
}

type relayRequest struct {
	method  string
	url     string
	host    string
	headers map[string][]string
	body    string
}

func (q relayRequest) do(t *testing.T) (int, string, http.Header) {
	t.Helper()
	method := q.method
	if method == "" {
		method = http.MethodPost
	}
	req, err := http.NewRequest(method, q.url, strings.NewReader(q.body))
	if err != nil {
		t.Fatal(err)
	}
	if q.host != "" {
		req.Host = q.host
	}
	for k, vs := range q.headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func jsonHeaders(token string) map[string][]string {
	return map[string][]string{"Authorization": {"Bearer " + token}, "Content-Type": {"application/json"}}
}

const relayMessage = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_spaces","arguments":{}}}`

func TestTheRelayForwardsTheServersTokenAndTheBodyAndNeverTheLocalOne(t *testing.T) {
	r, p := newTestRelay(t)
	tools, _, err := r.Register("c7-1", relayServerToken)
	if err != nil {
		t.Fatal(err)
	}
	if tools.Token == relayServerToken || strings.Contains(tools.URL, relayServerToken) || tools.URL != r.URL() {
		t.Fatalf("the CLI is given %+v", tools)
	}
	status, body, header := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
	if status != 200 || !strings.Contains(body, `"result"`) || header.Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %q %v", status, body, header)
	}
	calls := p.seen()
	if len(calls) != 1 || calls[0] != (relayCallSeen{relayServerToken, "", relayMessage}) {
		t.Fatalf("the gate was asked %+v", calls)
	}
	if strings.Contains(calls[0].message, tools.Token) || calls[0].token == tools.Token {
		t.Fatal("the node-local token reached the gate")
	}
}

func TestOnlyTheRegisteredLocalTokenIsAcceptedAndEveryRefusalLooksAlike(t *testing.T) {
	r, p := newTestRelay(t)
	a, releaseA, _ := r.Register("c7-1", relayServerToken)
	b, _, _ := r.Register("c8-1", relayServerToken+"b")
	_, _, _ = r.Register("c9-1", relayServerToken+"c")
	releaseA()
	if reg, status := r.take(a.Token); reg != nil || status != http.StatusUnauthorized {
		t.Fatalf("a released token still finds its registration: %v %d", reg, status)
	}
	cases := map[string]map[string][]string{
		"no header":          {"Content-Type": {"application/json"}},
		"a wrong token":      jsonHeaders(strings.Repeat("0", 64)),
		"the server's token": jsonHeaders(relayServerToken),
		"a released token":   jsonHeaders(a.Token),
		"two headers":        {"Authorization": {"Bearer " + b.Token, "Bearer " + b.Token}, "Content-Type": {"application/json"}},
		"basic":              {"Authorization": {"Basic " + b.Token}, "Content-Type": {"application/json"}},
		"lowercase":          {"Authorization": {"bearer " + b.Token}, "Content-Type": {"application/json"}},
	}
	var first string
	for name, headers := range cases {
		status, body, _ := relayRequest{url: r.URL(), headers: headers, body: relayMessage}.do(t)
		if status != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, status)
		}
		if first == "" {
			first = body
		} else if body != first {
			t.Errorf("%s: a different refusal %q", name, body)
		}
	}
	if p.count() != 0 {
		t.Fatalf("%d calls reached the gate", p.count())
	}
}

func TestOnlyAPostToMCPOnTheLoopbackHostWithNoOriginIsServed(t *testing.T) {
	r, p := newTestRelay(t)
	tools, _, _ := r.Register("c7-1", relayServerToken)
	base := tools.URL
	for name, q := range map[string]relayRequest{
		"get":              {method: http.MethodGet, url: base, headers: jsonHeaders(tools.Token)},
		"put":              {method: http.MethodPut, url: base, headers: jsonHeaders(tools.Token), body: relayMessage},
		"delete":           {method: http.MethodDelete, url: base, headers: jsonHeaders(tools.Token)},
		"other path":       {url: strings.TrimSuffix(base, "/mcp") + "/mcp/x", headers: jsonHeaders(tools.Token), body: relayMessage},
		"root":             {url: strings.TrimSuffix(base, "/mcp") + "/", headers: jsonHeaders(tools.Token), body: relayMessage},
		"a query":          {url: base + "?a=b", headers: jsonHeaders(tools.Token), body: relayMessage},
		"a rebinding host": {url: base, host: "attacker.example:" + portOf(base), headers: jsonHeaders(tools.Token), body: relayMessage},
		"an origin":        {url: base, headers: map[string][]string{"Authorization": {"Bearer " + tools.Token}, "Content-Type": {"application/json"}, "Origin": {"http://127.0.0.1"}}, body: relayMessage},
		"an encoded path":  {url: strings.TrimSuffix(base, "/mcp") + "/mc%70", headers: jsonHeaders(tools.Token), body: relayMessage},
		"an empty query":   {url: base + "?", headers: jsonHeaders(tools.Token), body: relayMessage},
		"an empty origin":  {url: base, headers: map[string][]string{"Authorization": {"Bearer " + tools.Token}, "Content-Type": {"application/json"}, "Origin": {""}}, body: relayMessage},
		"two types":        {url: base, headers: map[string][]string{"Authorization": {"Bearer " + tools.Token}, "Content-Type": {"application/json", "application/json"}}, body: relayMessage},
		"form":             {url: base, headers: map[string][]string{"Authorization": {"Bearer " + tools.Token}, "Content-Type": {"text/plain"}}, body: relayMessage},
		"no type":          {url: base, headers: map[string][]string{"Authorization": {"Bearer " + tools.Token}}, body: relayMessage},
	} {
		if status, _, _ := q.do(t); status < 400 {
			t.Errorf("%s: %d", name, status)
		}
	}
	if p.count() != 0 {
		t.Fatalf("%d calls reached the gate", p.count())
	}
}

func portOf(url string) string {
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(strings.TrimSuffix(url, "/mcp"), "http://"))
	return port
}

func TestABodyTheGateWouldRefuseIsRefusedHereAndNothingIsSent(t *testing.T) {
	r, p := newTestRelay(t)
	tools, _, _ := r.Register("c7-1", relayServerToken)
	big := `{"a":"` + strings.Repeat("x", requestBodyLimit) + `"}`
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: big}).do(t); status != http.StatusRequestEntityTooLarge {
		t.Errorf("a big body: %d", status)
	}
	p.reply = func(context.Context, int) (RelayReply, error) { return RelayReply{}, ErrRelayArgument }
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: `[{"a":1}]`}).do(t); status != http.StatusBadRequest {
		t.Errorf("a batch: %d", status)
	}
}

func TestACallWhoseOutcomeIsUnknownIsSentOnceAndTheCLIGetsAFixedError(t *testing.T) {
	for name, failure := range map[string]error{
		"the gate failed": ErrRequestFailed,
		"the link closed": ErrLinkClosed,
	} {
		t.Run(name, func(t *testing.T) {
			r, p := newTestRelay(t)
			p.reply = func(context.Context, int) (RelayReply, error) { return RelayReply{}, failure }
			tools, _, _ := r.Register("c7-1", relayServerToken)
			status, body, _ := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
			if status != http.StatusBadGateway || strings.Contains(body, failure.Error()) || strings.Contains(body, relayServerToken) {
				t.Fatalf("got %d %q", status, body)
			}
			time.Sleep(50 * time.Millisecond)
			if p.count() != 1 {
				t.Fatalf("the call was sent %d times", p.count())
			}
		})
	}
}

func TestTheServersStatusesAndBodiesReachTheCLIAndAnApprovalRefusalIsItsReadableResult(t *testing.T) {
	r, p := newTestRelay(t)
	tools, _, _ := r.Register("c7-1", relayServerToken)
	for _, c := range []struct {
		status, want int
		body         string
	}{
		{200, 200, `{"result":1}`},
		{202, 202, ``},
		{401, 401, `{"error":"x"}`},
		{404, 404, `{"error":"y"}`},
		{409, 200, `{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[{"type":"text","text":"waits (node_tool_approval_required)"}]}}`},
		{409, 409, `{"error":"x"}`},
		{409, 409, ``},
		{409, 409, `{"jsonrpc":"2.0","id":3,"result":{"isError":false,"content":[{"type":"text","text":"node_tool_approval_required"}]}}`},
		{409, 409, `{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[{"type":"text","text":"another conflict"}]}}`},
		{409, 409, `{"jsonrpc":"2.0","result":{"isError":true,"content":[{"type":"text","text":"node_tool_approval_required"}]}}`},
		{409, 409, `not json node_tool_approval_required`},
		{409, 409, `{"jsonrpc":"1.0","id":3,"result":{"isError":true,"content":[{"type":"text","text":"node_tool_approval_required"}]}}`},
		{409, 409, `{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[]}}`},
		{409, 409, `{"jsonrpc":"2.0","id":3,"result":{"isError":true}}`},
		{409, 409, `{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[{"text":"node_tool_approval_required"},{"text":"x"}]}}`},
		{500, 500, `{"error":"z"}`},
		{500, 500, `{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[{"type":"text","text":"waits (node_tool_approval_required)"}]}}`},
		{400, 400, `{"jsonrpc":"2.0","id":3,"result":{"isError":true,"content":[{"type":"text","text":"waits (node_tool_approval_required)"}]}}`},
		{409, 409, `{"jsonrpc":"2.0","id":null,"result":{"isError":true,"content":[{"type":"text","text":"waits (node_tool_approval_required)"}]}}`},
	} {
		p.reply = func(context.Context, int) (RelayReply, error) {
			return RelayReply{Status: c.status, Body: []byte(c.body)}, nil
		}
		status, body, header := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
		if status != c.want || body != c.body || (c.body != "" && header.Get("Content-Type") != "application/json") {
			t.Errorf("server %d: got %d %q %v", c.status, status, body, header)
		}
	}
}

func TestNoMoreThanFourCallsPerExecutionAndEightInAllAreInFlight(t *testing.T) {
	r, p := newTestRelay(t)
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	p.reply = func(ctx context.Context, _ int) (RelayReply, error) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return RelayReply{Status: 200, Body: []byte(`{}`)}, nil
	}
	var tokens []string
	var rels []func()
	for i := range 3 {
		tools, rel, err := r.Register("c"+string(rune('1'+i)), relayServerToken)
		if err != nil {
			t.Fatal(err)
		}
		tokens, rels = append(tokens, tools.Token), append(rels, rel)
	}
	results := make(chan int, 16)
	fire := func(token string) {
		go func() {
			status, _, _ := relayRequest{url: r.URL(), headers: jsonHeaders(token), body: relayMessage}.do(t)
			results <- status
		}()
	}
	for range 4 {
		fire(tokens[0])
		<-entered
	}
	fire(tokens[0])
	if status := <-results; status != http.StatusTooManyRequests {
		t.Fatalf("the fifth call of one execution: %d", status)
	}
	for range 4 {
		fire(tokens[1])
		<-entered
	}
	fire(tokens[2])
	if status := <-results; status != http.StatusTooManyRequests {
		t.Fatalf("the ninth call: %d", status)
	}
	if p.count() != 8 {
		t.Fatalf("%d calls reached the gate", p.count())
	}
	close(release)
	for range 8 {
		if status := <-results; status != 200 {
			t.Fatalf("a held call ended with %d", status)
		}
	}
	fire(tokens[2])
	<-entered
	if status := <-results; status != 200 {
		t.Fatalf("a slot was not given back: %d", status)
	}
	for _, rel := range rels {
		rel()
	}
}

func TestReleasingARegistrationCancelsItsCallsAndEndsItsToken(t *testing.T) {
	r, p := newTestRelay(t)
	started := make(chan struct{})
	p.reply = func(ctx context.Context, _ int) (RelayReply, error) {
		close(started)
		<-ctx.Done()
		return RelayReply{}, ctx.Err()
	}
	tools, release, _ := r.Register("c7-1", relayServerToken)
	done := make(chan int, 1)
	go func() {
		status, _, _ := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
		done <- status
	}()
	<-started
	release()
	select {
	case status := <-done:
		if status != http.StatusBadGateway {
			t.Fatalf("the cancelled call: %d", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call outlived its registration")
	}
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}).do(t); status != http.StatusUnauthorized {
		t.Fatalf("a call after the release: %d", status)
	}
	release()
}

func TestAnExecutionHasOneRegistrationAndTheListenerIsLoopbackAndStable(t *testing.T) {
	r, _ := newTestRelay(t)
	a, relA, err := r.Register("c7-1", relayServerToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Register("c7-1", relayServerToken); !errors.Is(err, ErrToolRelayTaken) {
		t.Fatalf("a second registration: %v", err)
	}
	relA()
	r.mu.Lock()
	held := len(r.byHash)
	r.mu.Unlock()
	if held != 0 {
		t.Fatalf("a released registration is still held: %d", held)
	}
	b, _, err := r.Register("c7-1", relayServerToken)
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	if a.URL != b.URL || a.Token == b.Token {
		t.Fatalf("%+v %+v", a, b)
	}
	host, _, _ := net.SplitHostPort(strings.TrimPrefix(strings.TrimSuffix(a.URL, "/mcp"), "http://"))
	if host != "127.0.0.1" {
		t.Fatalf("listening on %s", host)
	}
	for _, bad := range []struct{ exec, token string }{{"", relayServerToken}, {"c8-1", ""}, {"c8-1", "has space"}, {"c8-1", strings.Repeat("a", relayTokenMax+1)}} {
		if _, _, err := r.Register(bad.exec, bad.token); !errors.Is(err, ErrToolRelayInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestClosingTheRelayEndsEverythingAndRefusesNewRegistrations(t *testing.T) {
	r, p := newTestRelay(t)
	tools, _, _ := r.Register("c7-1", relayServerToken)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if res, err := http.Post(tools.URL, "application/json", bytes.NewReader([]byte(relayMessage))); err == nil {
		_ = res.Body.Close()
		t.Fatal("the listener still answers")
	}
	if _, _, err := r.Register("c8-1", relayServerToken); !errors.Is(err, ErrToolRelayClosed) {
		t.Fatalf("a registration after the close: %v", err)
	}
	if p.count() != 0 {
		t.Fatal("a call reached the gate")
	}
}

func TestNothingIsRegisteredBeforeTheGateIsAttached(t *testing.T) {
	r, err := NewToolRelay()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, _, err := r.Register("c7-1", relayServerToken); !errors.Is(err, ErrToolRelayNoGate) {
		t.Fatalf("got %v", err)
	}
	r.Use(&fakePoster{})
	if _, _, err := r.Register("c7-1", relayServerToken); err != nil {
		t.Fatalf("after attaching: %v", err)
	}
}

func TestABusyGateIsATemporaryRefusalAndAnUnknownOutcomeIsNot(t *testing.T) {
	for failure, want := range map[error]struct {
		status int
		body   string
	}{
		ErrRequestBusy:     {http.StatusServiceUnavailable, "the gate is busy and the call was not made"},
		ErrTooManyRequests: {http.StatusServiceUnavailable, "the gate is busy and the call was not made"},
		ErrRequestFailed:   {http.StatusBadGateway, "the outcome of this call is unknown"},
		ErrLinkClosed:      {http.StatusBadGateway, "the outcome of this call is unknown"},
	} {
		r, p := newTestRelay(t)
		p.reply = func(context.Context, int) (RelayReply, error) { return RelayReply{}, failure }
		tools, _, _ := r.Register("c7-1", relayServerToken)
		if status, body, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}).do(t); status != want.status || body != want.body {
			t.Errorf("%v: %d %q, want %d %q", failure, status, body, want.status, want.body)
		}
	}
}

func TestAReplyThatArrivesAfterTheReleaseIsDiscarded(t *testing.T) {
	r, p := newTestRelay(t)
	entered, proceed := make(chan struct{}), make(chan struct{})
	p.reply = func(context.Context, int) (RelayReply, error) {
		close(entered)
		<-proceed
		return RelayReply{Status: 200, Body: []byte(`{"jsonrpc":"2.0","id":1,"result":{"secret":"late"}}`)}, nil
	}
	tools, release, _ := r.Register("c7-1", relayServerToken)
	out := make(chan string, 1)
	go func() {
		status, body, _ := relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
		out <- strings.Join([]string{http.StatusText(status), body}, "|")
	}()
	<-entered
	release()
	close(proceed)
	if got := <-out; strings.Contains(got, "late") || !strings.HasPrefix(got, "Bad Gateway") {
		t.Fatalf("the late reply reached the CLI: %q", got)
	}
}

func TestTheContextOfACallIsEndedWhenTheReleaseReturns(t *testing.T) {
	for i := range 100 {
		r, p := newTestRelay(t)
		entered, released := make(chan context.Context, 1), make(chan struct{})
		p.reply = func(ctx context.Context, _ int) (RelayReply, error) {
			entered <- ctx
			<-released
			return RelayReply{Status: 200, Body: []byte(`{}`)}, nil
		}
		tools, release, _ := r.Register("c7-1", relayServerToken)
		done := make(chan struct{})
		go func() {
			defer close(done)
			relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}.do(t)
		}()
		ctx := <-entered
		release()
		if ctx.Err() == nil {
			t.Errorf("round %d: the call's context was still live when the release returned", i)
		}
		close(released)
		<-done
		if t.Failed() {
			return
		}
	}
}

func TestARequestThatFinishesReadingAfterTheReleaseIsNotForwarded(t *testing.T) {
	r, p := newTestRelay(t)
	tools, release, _ := r.Register("c7-1", relayServerToken)
	pr, pw := io.Pipe()
	req, _ := http.NewRequest(http.MethodPost, tools.URL, pr)
	req.Header.Set("Authorization", "Bearer "+tools.Token)
	req.Header.Set("Content-Type", "application/json")
	got := make(chan int, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			got <- -1
			return
		}
		defer res.Body.Close()
		got <- res.StatusCode
	}()
	_, _ = pw.Write([]byte(`{"jsonrpc":"2.0",`))
	time.Sleep(100 * time.Millisecond)
	release()
	_, _ = pw.Write([]byte(`"id":1,"method":"ping"}`))
	_ = pw.Close()
	if status := <-got; status != http.StatusUnauthorized {
		t.Fatalf("status %d", status)
	}
	if p.count() != 0 {
		t.Fatalf("%d calls reached the gate", p.count())
	}
}

func TestASlowRequestCannotHoldASlotPastTheReadTimeout(t *testing.T) {
	defer func(old time.Duration) { toolRelayReadTimeout = old }(toolRelayReadTimeout)
	toolRelayReadTimeout = 300 * time.Millisecond
	r, _ := newTestRelay(t)
	tools, _, _ := r.Register("c7-1", relayServerToken)
	var conns []net.Conn
	for range toolRelayPerExecution {
		c, err := net.Dial("tcp", r.host)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		_, _ = c.Write([]byte("POST /mcp HTTP/1.1\r\nHost: " + r.host + "\r\nAuthorization: Bearer " + tools.Token + "\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{"))
	}
	t.Cleanup(func() {
		for _, c := range conns {
			_ = c.Close()
		}
	})
	time.Sleep(100 * time.Millisecond)
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}).do(t); status != http.StatusTooManyRequests {
		t.Fatalf("with every slot held by a slow body: %d", status)
	}
	time.Sleep(600 * time.Millisecond)
	if status, _, _ := (relayRequest{url: tools.URL, headers: jsonHeaders(tools.Token), body: relayMessage}).do(t); status != http.StatusOK {
		t.Fatalf("after the read timeout: %d", status)
	}
}
