package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
)

func TestTheNodeEnvelopeIsClosed(t *testing.T) {
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_spaces","arguments":{}}}`
	accepted := map[string]string{
		"initialize":   `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`,
		"initialized":  `{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		"ping":         `{"jsonrpc":"2.0","id":"a","method":"ping"}`,
		"list":         `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		"call":         call,
		"call meta":    `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_spaces","arguments":{},"_meta":{"progressToken":1}}}`,
		"white space":  " \n" + call + "\n ",
		"nested array": `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"a":[{"b":1},{"b":2}]}}}`,
	}
	for name, body := range accepted {
		if err := checkNodeMessage([]byte(body)); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
	refused := map[string]string{
		"a batch":                        `[` + call + `]`,
		"a call beside another":          call + call,
		"a trailing value":               call + ` 1`,
		"not an object":                  `"tools/call"`,
		"not JSON":                       `{"jsonrpc":`,
		"invalid UTF-8":                  "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\",\"params\":{\"x\":\"\xff\"}}",
		"a repeated method":              `{"jsonrpc":"2.0","id":1,"method":"ping","method":"tools/call"}`,
		"a repeated id":                  `{"jsonrpc":"2.0","id":1,"id":2,"method":"ping"}`,
		"a repeated argument":            `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_spaces","arguments":{"a":1,"a":2}}}`,
		"a repeated nested argument":     `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"o":{"a":1,"a":2}}}}`,
		"a repeated argument in a list":  `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"o":[{"a":1,"a":2}]}}}`,
		"a case variant of an argument":  `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"path":1,"Path":2}}}`,
		"a Kelvin sign variant":          `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"k":1,"\u212a":2}}}`,
		"a Unicode variant of an arg":    `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"s":1,"ſ":2}}}`,
		"a case variant of the method":   `{"jsonrpc":"2.0","id":1,"Method":"tools/call","params":{"name":"x"}}`,
		"a case variant of a param":      `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"Name":"list_spaces"}}`,
		"another envelope field":         `{"jsonrpc":"2.0","id":1,"method":"ping","extra":1}`,
		"another param field":            `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","extra":1}}`,
		"a call with no id":              `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"list_spaces","arguments":{}}}`,
		"a call with a null id":          `{"jsonrpc":"2.0","id":null,"method":"tools/call","params":{"name":"list_spaces","arguments":{}}}`,
		"a list with no id":              `{"jsonrpc":"2.0","method":"tools/list"}`,
		"a ping with no id":              `{"jsonrpc":"2.0","method":"ping"}`,
		"an initialize with no id":       `{"jsonrpc":"2.0","method":"initialize","params":{}}`,
		"initialized with an id":         `{"jsonrpc":"2.0","id":1,"method":"notifications/initialized"}`,
		"initialized with a null id":     `{"jsonrpc":"2.0","id":null,"method":"notifications/initialized"}`,
		"a call with no name":            `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"arguments":{}}}`,
		"a call with no params":          `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`,
		"a call with a numeric name":     `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":1}}`,
		"resources":                      `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		"prompts":                        `{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`,
		"a notification of another kind": `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{}}`,
		"a method with a space":          `{"jsonrpc":"2.0","id":1,"method":"tools/call "}`,
		"a reply instead of a request":   `{"jsonrpc":"2.0","id":1,"result":{}}`,
		"no method":                      `{"jsonrpc":"2.0","id":1}`,
		"a method that is not text":      `{"jsonrpc":"2.0","id":1,"method":1}`,
		"too deep":                       `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":` + strings.Repeat(`[`, maxNodeDepth+2) + strings.Repeat(`]`, maxNodeDepth+2) + `}}`,
	}
	for name, body := range refused {
		if err := checkNodeMessage([]byte(body)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

type admitted struct {
	name string
	args string
}

type nodeRig struct {
	f       *fixture
	mu      sync.Mutex
	seen    []admitted
	verdict func(name string) error
	h       http.Handler
}

func newNodeRig(t *testing.T) *nodeRig {
	t.Helper()
	f := newFixture(t)
	r := &nodeRig{f: f}
	r.h = ForNodes("test", f.tools).Bind(func(_ context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		r.mu.Lock()
		r.seen = append(r.seen, admitted{name, string(args)})
		verdict := r.verdict
		r.mu.Unlock()
		if verdict != nil {
			if err := verdict(name); err != nil {
				return agenttools.Caller{}, err
			}
		}
		return agenttools.Caller{Workspace: f.wsA, User: f.userA}, nil
	})
	return r
}

func (r *nodeRig) post(t *testing.T, body string, accept ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/node/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, a := range accept {
		req.Header.Set("Accept", a)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w
}

func (r *nodeRig) calls() []admitted {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

func toolCall(id int, name, args string) string {
	return `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

func TestANodeSpeaksTheWholeHandshakeWithOnlyJSONAccepted(t *testing.T) {
	r := newNodeRig(t)
	init := r.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`, "application/json")
	if init.Code != http.StatusOK || !strings.Contains(init.Body.String(), `"serverInfo"`) {
		t.Fatalf("initialize: %d %s", init.Code, init.Body)
	}
	if ack := r.post(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "application/json"); ack.Code != http.StatusAccepted || ack.Body.Len() != 0 {
		t.Fatalf("initialized: %d %q", ack.Code, ack.Body)
	}
	if ping := r.post(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, "application/json"); ping.Code != http.StatusOK || !strings.Contains(ping.Body.String(), `"id":2`) {
		t.Fatalf("ping: %d %s", ping.Code, ping.Body)
	}
	if len(r.calls()) != 0 {
		t.Fatalf("the handshake asked for admission: %v", r.calls())
	}
}

func TestANodeListsExactlyWhatItMayCall(t *testing.T) {
	r := newNodeRig(t)
	listed, _ := r.listed(t)
	var want []string
	for _, d := range agenttools.Definitions() {
		if d.OnComputers() {
			want = append(want, d.Name)
		}
	}
	slices.Sort(listed)
	slices.Sort(want)
	if !slices.Equal(listed, want) || len(listed) == 0 {
		t.Fatalf("listed %v, eligible %v", listed, want)
	}
	for _, name := range []string{"search_conversations", "routine_notify", "browser_open", "browser_help"} {
		if slices.Contains(listed, name) {
			t.Errorf("%s is offered to a computer", name)
		}
		w := r.post(t, toolCall(4, name, `{}`), "application/json")
		if strings.Contains(w.Body.String(), `"isError":false`) || !strings.Contains(w.Body.String(), "error") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if len(r.calls()) != 0 {
		t.Fatalf("a tool outside the catalog reached admission: %v", r.calls())
	}
}

func resultText(t *testing.T, w *httptest.ResponseRecorder) (string, bool) {
	t.Helper()
	var out struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Result.Content) != 1 {
		t.Fatalf("%v: %d %s", err, w.Code, w.Body)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}

func TestTheAdmissionSeesTheNameAndArgumentsThatRun(t *testing.T) {
	r := newNodeRig(t)
	all := fmt.Sprintf(`{"space_id":%d}`, r.f.spaceA)
	after := fmt.Sprintf(`{"space_id":%d,"after":1}`, r.f.spaceA)
	text, isError := resultText(t, r.post(t, toolCall(4, "list_boards", all), "application/json"))
	if isError || !strings.Contains(text, `"name":"Personal"`) {
		t.Fatalf("list_boards with no cursor: %v %s", isError, text)
	}
	text, isError = resultText(t, r.post(t, toolCall(5, "list_boards", after), "application/json"))
	if isError || text != `{"boards":[]}` {
		t.Fatalf("list_boards past the only board: %v %s", isError, text)
	}
	spaces, isError := resultText(t, r.post(t, toolCall(6, "list_spaces", `{}`), "application/json"))
	if isError || strings.Contains(spaces, "boards") || !strings.Contains(spaces, `"spaces"`) {
		t.Fatalf("list_spaces: %v %s", isError, spaces)
	}
	got := r.calls()
	if len(got) != 3 || got[0] != (admitted{"list_boards", all}) || got[1] != (admitted{"list_boards", after}) || got[2] != (admitted{"list_spaces", `{}`}) {
		t.Fatalf("admission saw %v", got)
	}
}

func TestAnApprovalRefusalIsA409WithAReadableResultForTheSameRequest(t *testing.T) {
	r := newNodeRig(t)
	r.verdict = func(name string) error {
		if name == "list_spaces" {
			return &agenttools.Refusal{Status: http.StatusConflict, Code: apierr.CodeNodeToolApproval, Message: "waits for approval"}
		}
		return nil
	}
	w := r.post(t, toolCall(6, "list_spaces", `{}`), "application/json")
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var out struct {
		ID     int `json:"id"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ID != 6 || !out.Result.IsError || len(out.Result.Content) != 1 ||
		!strings.Contains(out.Result.Content[0].Text, "waits for approval") || !strings.Contains(out.Result.Content[0].Text, string(apierr.CodeNodeToolApproval)) {
		t.Fatalf("%v: %s", err, w.Body)
	}
	r.verdict = nil
	if next := r.post(t, toolCall(7, "list_spaces", `{}`), "application/json"); next.Code != http.StatusOK {
		t.Fatalf("the next call: %d %s", next.Code, next.Body)
	}
}

func TestAnotherRefusalKeepsStatus200AndNeverLooksLikeAnApproval(t *testing.T) {
	r := newNodeRig(t)
	r.verdict = func(string) error {
		return &agenttools.Refusal{Status: http.StatusUnauthorized, Message: "token gone"}
	}
	w := r.post(t, toolCall(8, "list_spaces", `{}`), "application/json")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "token gone") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestOnlyTheFiveMessagesOfAComputerReachTheSDK(t *testing.T) {
	r := newNodeRig(t)
	for name, body := range map[string]string{
		"a batch":         `[` + toolCall(1, "list_spaces", `{}`) + `]`,
		"resources":       `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		"an id-less call": `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"list_spaces","arguments":{}}}`,
		"two keys":        `{"jsonrpc":"2.0","id":1,"method":"tools/call","method":"ping"}`,
	} {
		if w := r.post(t, body, "application/json"); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/node/mcp", nil)
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
	big := bytes.Repeat([]byte("a"), maxBody+1)
	if w := r.post(t, `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"`+string(big)+`"}}`, "application/json"); w.Code != http.StatusBadRequest {
		t.Errorf("an oversized body: %d", w.Code)
	}
	if len(r.calls()) != 0 {
		t.Fatalf("admission was asked: %v", r.calls())
	}
}

type countingWriter struct {
	http.ResponseWriter
	statuses []int
}

func (c *countingWriter) WriteHeader(code int) {
	c.statuses = append(c.statuses, code)
	c.ResponseWriter.WriteHeader(code)
}

func TestAnApprovalWriterSendsOneStatusHoweverManyTimesItWrites(t *testing.T) {
	for name, waiting := range map[string]bool{"waiting": true, "not waiting": false} {
		inner := &countingWriter{ResponseWriter: httptest.NewRecorder()}
		flag := new(atomic.Bool)
		flag.Store(waiting)
		w := &approvalWriter{ResponseWriter: inner, waiting: flag}
		_, _ = w.Write([]byte("a"))
		_, _ = w.Write([]byte("b"))
		w.WriteHeader(http.StatusTeapot)
		want := http.StatusOK
		if waiting {
			want = http.StatusConflict
		}
		if len(inner.statuses) != 1 || inner.statuses[0] != want {
			t.Errorf("%s: statuses %v, want one %d", name, inner.statuses, want)
		}
	}
}

func TestAMessageTheRouteDoesNotKnowIsA400WithTheDocumentedCode(t *testing.T) {
	r := newNodeRig(t)
	w := r.post(t, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, "application/json")
	var out struct {
		Code apierr.Code `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusBadRequest || out.Code != apierr.CodeBadRequest {
		t.Fatalf("%v: %d %s", err, w.Code, w.Body)
	}
	if len(r.calls()) != 0 {
		t.Fatalf("a refused message reached admission: %v", r.calls())
	}
}

func TestAnApprovalWriterNeverLeavesTheTypeOfWhatItWritesToTheBrowser(t *testing.T) {
	for name, set := range map[string]string{"none": "", "json": "application/json", "stream": "text/event-stream"} {
		rec := httptest.NewRecorder()
		if set != "" {
			rec.Header().Set("Content-Type", set)
		}
		w := &approvalWriter{ResponseWriter: rec, waiting: new(atomic.Bool)}
		_, _ = w.Write([]byte("{}"))
		want := set
		if want == "" {
			want = "application/json"
		}
		if got := rec.Header().Get("Content-Type"); got != want {
			t.Errorf("%s: content type %q, want %q", name, got, want)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: nosniff %q", name, got)
		}
	}
}

func TestACallEndsWhenItsRequestsDeadlineOrCancellationDoes(t *testing.T) {
	for name, end := range map[string]func() (context.Context, context.CancelFunc){
		"a deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 300*time.Millisecond)
		},
		"a cancellation": func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(300*time.Millisecond, cancel)
			return ctx, cancel
		},
	} {
		f := newFixture(t)
		h := ForNodes("test", f.tools).Bind(func(ctx context.Context, _ string, _ json.RawMessage) (agenttools.Caller, error) {
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
			return agenttools.Caller{}, ctx.Err()
		})
		ctx, cancel := end()
		r := httptest.NewRequest(http.MethodPost, "/node/mcp", strings.NewReader(toolCall(1, "list_spaces", `{}`))).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		start := time.Now()
		h.ServeHTTP(httptest.NewRecorder(), r)
		cancel()
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s: the call ran %v", name, took)
		}
	}
}

func (r *nodeRig) listed(t *testing.T) ([]string, []int) {
	t.Helper()
	var names []string
	var sizes []int
	cursor := ""
	for page := 0; ; page++ {
		params := ""
		if cursor != "" {
			params = `,"params":{"cursor":"` + cursor + `"}`
		}
		w := r.post(t, `{"jsonrpc":"2.0","id":3,"method":"tools/list"`+params+`}`, "application/json")
		sizes = append(sizes, w.Body.Len())
		var out struct {
			Result struct {
				Tools      []struct{ Name string } `json:"tools"`
				NextCursor string                  `json:"nextCursor"`
			} `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		for _, tool := range out.Result.Tools {
			names = append(names, tool.Name)
		}
		if cursor = out.Result.NextCursor; cursor == "" {
			return names, sizes
		}
		if page > 100 {
			t.Fatal("the list does not end")
		}
	}
}

func TestTheToolListComesInPagesThatFitTheRelay(t *testing.T) {
	const relayReplyLimit = 32<<10 - 1
	_, sizes := newNodeRig(t).listed(t)
	if len(sizes) < 2 {
		t.Fatalf("the list came in %d page", len(sizes))
	}
	for i, size := range sizes {
		if size > relayReplyLimit {
			t.Errorf("page %d is %d bytes", i, size)
		}
	}
}

func TestAReplyTheSDKRefusesBeforeAnyToolStillCarriesNosniffWhenItsStatusIsSent(t *testing.T) {
	r := newNodeRig(t)
	req := httptest.NewRequest(http.MethodPost, "/node/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "tools/list")
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	res := w.Result()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("the SDK did not refuse the mismatched header: %d %s", res.StatusCode, w.Body)
	}
	if got := res.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("a reply the SDK sent with its status first: nosniff %q, type %q", got, res.Header.Get("Content-Type"))
	}
}
