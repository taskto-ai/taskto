//go:build unix

package cliworker_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type nodeAPI struct {
	t       *testing.T
	h       *nodeHarness
	handler http.Handler
	client  *cliworker.Remote
}

func newNodeAPI(t *testing.T, h *nodeHarness) *nodeAPI {
	t.Helper()
	handler, err := cliworker.NewNodeHandler(h.w, nacct(1))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		if strings.HasPrefix(target, "node:") {
			target = addr
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &nodeAPI{t: t, h: h, handler: handler, client: cliworker.NewRemoteWith(&http.Client{Transport: tr})}
}

type countingBody struct {
	r    io.Reader
	read atomic.Int32
}

func (c *countingBody) Read(p []byte) (int, error) {
	c.read.Add(1)
	return c.r.Read(p)
}

func (n *nodeAPI) do(method, path, rawQuery string, body io.Reader, identities ...string) *httptest.ResponseRecorder {
	n.t.Helper()
	req := httptest.NewRequest(method, "/x", body)
	req.URL.Path, req.URL.RawQuery = path, rawQuery
	for _, id := range identities {
		req.Header.Add("X-Taskto-Identity", id)
	}
	rec := httptest.NewRecorder()
	n.handler.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e cliworker.NodeErrorReply
	if err := cliworker.DecodeStrict(strings.NewReader(rec.Body.String()), cliworker.NodeMaxErrorReply, &e); err != nil {
		t.Fatalf("%d %q is not an error reply: %v", rec.Code, rec.Body.String(), err)
	}
	if rec.Header().Get("Content-Type") != "application/json" || e.Error == "" || e.Code == "" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	return e.Code
}

func TestNodeRoutesAreClosedAndEveryMethodIsAnswered(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	served := map[string]string{
		"/turns":                "GET, POST",
		"/turns/x":              "GET",
		"/turns/x/events":       "GET",
		"/turns/x/stop":         "POST",
		"/permissions":          "GET",
		"/permissions/answer":   "POST",
		"/logins":               "POST",
		"/logins/1/claude":      "DELETE, GET",
		"/logins/1/claude/code": "POST",
		"/status/1/claude":      "GET",
		"/logout":               "POST",
		"/files/1/7/put":        "POST",
		"/files/1/7/collect":    "POST",
		"/files/1/7":            "DELETE",
	}
	methods := []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}
	for path, allow := range served {
		for _, method := range methods {
			body := &countingBody{r: strings.NewReader(`{}`)}
			rec := n.do(method, path, "", body)
			if strings.Contains(allow, method) {
				if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
					t.Errorf("%s %s: %d", method, path, rec.Code)
				}
				continue
			}
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != allow || body.read.Load() != 0 {
				t.Errorf("%s %s: %d, Allow %q, body read %d", method, path, rec.Code, rec.Header().Get("Allow"), body.read.Load())
			}
			if method != "HEAD" && errorCode(t, rec) != "method_not_allowed" {
				t.Errorf("%s %s: %s", method, path, rec.Body.String())
			}
		}
	}
	for _, path := range []string{
		"/", "/health", "/turns/", "//turns", "/turns//events", "/turns/x/events/", "/turns//", "/turns/x/tools-token",
		"/turns/x/y/z", "/logins/0/claude", "/logins/01/claude", "/logins/+1/claude", "/logins/1/opencode", "/logins/1/claude/x", "/logins/1/claude/code/", "/logins//claude", "/logins/1/%63laude/%2F", "/status/1/claude/code", "/status", "/logins/", "/logout/", "/available", "/forget", "/reconcile",
		"/permissions/", "/permissions/x", "/permissions/answer/", "/browser/users/1", "turns",
		"/files", "/files/", "/files/1", "/files/1/7/", "/files/1/7/put/", "/files/1/7/x", "/files/1/7/put/x", "/files/x/7", "/files/1/x", "/files/1/7/collect/x",
	} {
		for _, method := range []string{"GET", "POST", "HEAD", "PUT", "DELETE"} {
			body := &countingBody{r: strings.NewReader(`{}`)}
			rec := n.do(method, path, "", body)
			if rec.Code != http.StatusNotFound || body.read.Load() != 0 || rec.Header().Get("Allow") != "" {
				t.Errorf("%s %s: %d, Allow %q, body read %d", method, path, rec.Code, rec.Header().Get("Allow"), body.read.Load())
			}
			if method != "HEAD" && errorCode(t, rec) != "not_found" {
				t.Errorf("%s %s: %s", method, path, rec.Body.String())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Errorf("a refused request paired the node")
	}
}

func startWaiting(t *testing.T, n *nodeAPI) cliowner.Account {
	t.Helper()
	touch := &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}
	n.h.dirs(t, 1, cliworker.Codex, clitest.Scenario{Tool: touch})
	spec := nspec("t", 1, cliworker.Codex, "go")
	if attached, err := n.client.StartNodeTurn(t.Context(), spec); err != nil || attached {
		t.Fatalf("start: %v %v", attached, err)
	}
	nodeQuestion(t, n.h, 1)
	return nacct(1)
}

func TestNodeRoutesCheckTheWholePairBeforeAskingTheWorker(t *testing.T) {
	n := newNodeAPI(t, newNode(t, nil))
	a := startWaiting(t, n)
	mine, other := a.Identity, cliworker.IdentityForTest(2)
	variants := []struct {
		name       string
		query      string
		identities []string
		status     int
		code       string
	}{
		{"no identity", "user=1", nil, 400, "invalid"},
		{"two identities", "user=1", []string{mine, mine}, 400, "invalid"},
		{"malformed identity", "user=1", []string{"not-an-identity"}, 409, "unknown_account"},
		{"another identity", "user=1", []string{other}, 409, "unknown_account"},
		{"another number", "user=2", []string{mine}, 409, "unknown_account"},
		{"another pair", "user=2", []string{other}, 409, "unknown_account"},
		{"signed number", "user=%2B1", []string{mine}, 400, "invalid"},
		{"padded number", "user=01", []string{mine}, 400, "invalid"},
		{"empty number", "user=", []string{mine}, 400, "invalid"},
		{"no number", "", []string{mine}, 400, "invalid"},
		{"repeated number", "user=1&user=1", []string{mine}, 400, "invalid"},
		{"unknown key", "user=1&extra=1", []string{mine}, 400, "invalid"},
		{"malformed query", "user=1&bad=%zz", []string{mine}, 400, "invalid"},
		{"malformed repeat", "user=1&user=%zz", []string{mine}, 400, "invalid"},
	}
	routes := []struct{ method, path, extra string }{
		{"GET", "/turns", ""},
		{"GET", "/turns/t", ""},
		{"GET", "/turns/t/events", "&after=0"},
		{"POST", "/turns/t/stop", ""},
		{"GET", "/permissions", "&conversation=7"},
	}
	for _, rt := range routes {
		for _, v := range variants {
			query := v.query
			if query != "" {
				query += rt.extra
			} else if rt.extra != "" {
				query = rt.extra[1:]
			}
			rec := n.do(rt.method, rt.path, query, nil, v.identities...)
			if rec.Code != v.status || errorCode(t, rec) != v.code {
				t.Errorf("%s %s with %s: %d %s", rt.method, rt.path, v.name, rec.Code, rec.Body.String())
			}
		}
	}
	answer := func(user int64, allow string, identities ...string) *httptest.ResponseRecorder {
		q := nodeQuestion(t, n.h, 1)
		return n.do("POST", "/permissions/answer", "", strings.NewReader(fmt.Sprintf(`{"user":%d,"conversation":7,"id":%q%s}`, user, q.ID, allow)), identities...)
	}
	checks := []struct {
		name   string
		rec    *httptest.ResponseRecorder
		status int
	}{
		{"answer without an identity", answer(1, `,"allow":true`), 400},
		{"answer with two identities", answer(1, `,"allow":true`, mine, mine), 400},
		{"answer for another number", answer(2, `,"allow":true`, mine), 409},
		{"answer under another identity", answer(1, `,"allow":true`, other), 409},
		{"answer with no verdict", answer(1, "", mine), 400},
		{"answer with a null verdict", answer(1, `,"allow":null`, mine), 400},
	}
	spec := nspec("t", 1, cliworker.Codex, "go")
	spec.ID = "u"
	body, _ := json.Marshal(spec)
	checks = append(checks, []struct {
		name   string
		rec    *httptest.ResponseRecorder
		status int
	}{
		{"start under another identity header", n.do("POST", "/turns", "", strings.NewReader(string(body)), other), 409},
		{"start without an identity", n.do("POST", "/turns", "", strings.NewReader(string(body))), 400},
		{"start with two identities", n.do("POST", "/turns", "", strings.NewReader(string(body)), mine, mine), 400},
	}...)
	for _, c := range checks {
		if c.rec.Code != c.status {
			t.Errorf("%s: %d %s", c.name, c.rec.Code, c.rec.Body.String())
		}
	}
	turn, err := n.h.w.NodeTurnOf(a, "t")
	if err != nil || turn.Over() {
		t.Fatalf("a refused request changed the turn: %v", err)
	}
	if _, err := n.h.w.NodeTurnOf(a, "u"); err == nil {
		t.Fatalf("a refused start made a turn")
	}
	qs, err := n.client.NodePermissions(t.Context(), a, 7)
	if err != nil || len(qs) != 1 {
		t.Fatalf("the question did not stay: %v %v", qs, err)
	}
	if err := n.client.Answer(t.Context(), a, 7, qs[0].ID, false); err != nil {
		t.Fatal(err)
	}
	guard := cliworker.NewNodeEventGuard(cliworker.Codex, "", "", nil)
	if events, _, err := n.client.NodeEvents(t.Context(), a, "t", 0, guard); err != nil || len(events) == 0 {
		t.Fatalf("the paired account's own read: %v", err)
	}
}

func TestNodeBodiesAreStrictAndStartNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	spec := nspec("t", 1, cliworker.Codex, "go")
	good, _ := json.Marshal(spec)
	mine := spec.Identity
	pad := strings.Repeat(" ", cliworker.NodeMaxStartBody)
	starts := map[string]string{
		"unknown field":  strings.Replace(string(good), `{`, `{"extra":1,`, 1),
		"duplicate key":  strings.Replace(string(good), `{`, `{"id":"t",`, 1),
		"case variant":   strings.Replace(string(good), `"prompt"`, `"Prompt"`, 1),
		"trailing value": string(good) + `{}`,
		"oversize":       string(good) + pad,
		"proxy field":    strings.Replace(string(good), `{`, `{"proxy":{"token":"x"},`, 1),
		"empty":          ``,
		"array":          `[]`,
	}
	for name, body := range starts {
		rec := n.do("POST", "/turns", "", strings.NewReader(body), mine)
		if rec.Code != 400 || errorCode(t, rec) != "invalid" {
			t.Errorf("start with %s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Errorf("a refused start paired the node")
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Errorf("a refused start made a turn: %v", turns)
	}
	if rec := n.do("POST", "/turns", "", strings.NewReader(string(good)), mine); rec.Code != 200 {
		t.Fatalf("the good start: %d %s", rec.Code, rec.Body.String())
	}
	waitDone(t, mustTurn(t, h, "t"), 30*time.Second)
}

func mustTurn(t *testing.T, h *nodeHarness, id string) *cliworker.Turn {
	t.Helper()
	turn, err := h.w.NodeTurnOf(nacct(1), id)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func TestNodeAnswerNeedsAVerdictAndStrictFields(t *testing.T) {
	n := newNodeAPI(t, newNode(t, nil))
	a := startWaiting(t, n)
	q := nodeQuestion(t, n.h, 1)
	bodies := map[string]string{
		"no verdict":      fmt.Sprintf(`{"user":1,"conversation":7,"id":%q}`, q.ID),
		"null verdict":    fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":null}`, q.ID),
		"empty id":        `{"user":1,"conversation":7,"id":"","allow":true}`,
		"no conversation": fmt.Sprintf(`{"user":1,"id":%q,"allow":true}`, q.ID),
		"unknown field":   fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":true,"x":1}`, q.ID),
		"duplicate key":   fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":false,"allow":true}`, q.ID),
		"case variant":    fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"Allow":true}`, q.ID),
		"trailing value":  fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":true}{}`, q.ID),
		"oversize":        fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":true}`, q.ID) + strings.Repeat(" ", cliworker.NodeMaxSmallBody),
	}
	for name, body := range bodies {
		rec := n.do("POST", "/permissions/answer", "", strings.NewReader(body), a.Identity)
		if rec.Code != 400 || errorCode(t, rec) != "invalid" {
			t.Errorf("answer with %s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if qs, _ := n.h.w.NodeQuestions(a, 7); len(qs) != 1 {
		t.Fatalf("a refused answer consumed the question: %v", qs)
	}
	if err := n.client.Answer(t.Context(), a, 7, q.ID, false); err != nil {
		t.Fatal(err)
	}
	waitDone(t, mustTurn(t, n.h, "t"), 30*time.Second)
}

func TestNodeEventsCursorIsCodedAndNeverReplays(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.run(t, nspec("t", 1, cliworker.Codex, "go"))
	mine := cliworker.IdentityForTest(1)
	for _, after := range []string{"after=1&after=%zz", "", "after=", "after=-1", "after=abc", "after=01", "after=%2B1", "after=1&after=2", "after=20001", "after=99999999999999999999"} {
		query := "user=1"
		if after != "" {
			query += "&" + after
		}
		rec := n.do("GET", "/turns/t/events", query, nil, mine)
		if rec.Code != 400 || errorCode(t, rec) != "invalid" {
			t.Errorf("cursor %q: %d %s", after, rec.Code, rec.Body.String())
		}
	}
	if rec := n.do("GET", "/turns/nothing/events", "user=1&after=0", nil, mine); rec.Code != 404 || errorCode(t, rec) != "not_found" {
		t.Errorf("an unknown turn: %d %s", rec.Code, rec.Body.String())
	}
}

func TestNodeQuestionsNeedACanonicalConversation(t *testing.T) {
	n := newNodeAPI(t, newNode(t, nil))
	mine := cliworker.IdentityForTest(1)
	for _, query := range []string{"user=1", "user=1&conversation=", "user=1&conversation=0", "user=1&conversation=-7", "user=1&conversation=07", "user=1&conversation=7&conversation=7", "user=1&conversation=7&conversation=%zz", "user=1&conversation=x"} {
		rec := n.do("GET", "/permissions", query, nil, mine)
		if rec.Code != 400 || errorCode(t, rec) != "invalid" {
			t.Errorf("%q: %d %s", query, rec.Code, rec.Body.String())
		}
	}
	if rec := n.do("GET", "/permissions", "user=1&conversation=7", nil, mine); rec.Code != 200 || rec.Body.String() != "{\"requests\":[]}\n" {
		t.Errorf("an unpaired node: %d %q", rec.Code, rec.Body.String())
	}
}

func pagesOf(t *testing.T, n *nodeAPI, id string) []cliworker.NodeEventsPage {
	t.Helper()
	var pages []cliworker.NodeEventsPage
	after := 0
	for {
		rec := n.do("GET", "/turns/"+id+"/events", fmt.Sprintf("user=1&after=%d", after), nil, cliworker.IdentityForTest(1))
		if rec.Code != 200 || rec.Body.Len() > cliworker.NodePageBytes {
			t.Fatalf("page after %d: %d, %d bytes", after, rec.Code, rec.Body.Len())
		}
		var page cliworker.NodeEventsPage
		if err := cliworker.DecodeStrict(strings.NewReader(rec.Body.String()), cliworker.NodeMaxEventsReply, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Events) == 0 || len(page.Events) > cliworker.NodePageEvents {
			t.Fatalf("page after %d has %d events", after, len(page.Events))
		}
		pages = append(pages, page)
		after += len(page.Events)
		if page.Done {
			return pages
		}
	}
}

func TestNodeEventsPagesStopAtTheirCountAndByteBoundsAndStayWhole(t *testing.T) {
	cases := []struct {
		name     string
		scenario clitest.Scenario
		min      int
	}{
		{"many small events", clitest.Scenario{ExtraUsageEvents: 600}, 3},
		{"few escape-heavy events", clitest.Scenario{Answer: strings.Repeat("<", 64<<10-1)}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newNode(t, nil)
			n := newNodeAPI(t, h)
			h.dirs(t, 1, cliworker.Codex, c.scenario)
			h.run(t, nspec("t", 1, cliworker.Codex, "go"))
			pages := pagesOf(t, n, "t")
			if len(pages) < c.min {
				t.Fatalf("%d pages, want at least %d", len(pages), c.min)
			}
			for i, p := range pages {
				finished := i == len(pages)-1
				if p.Done != finished || (p.Events[len(p.Events)-1].Type == cliworker.EventDone) != finished {
					t.Errorf("page %d: done %v, last %v", i, p.Done, p.Events[len(p.Events)-1].Type)
				}
			}
			a := nacct(1)
			guard := cliworker.NewNodeEventGuard(cliworker.Codex, "", "", nil)
			after, done := 0, false
			for !done {
				events, d, err := n.client.NodeEvents(t.Context(), a, "t", after, guard)
				if err != nil || len(events) == 0 {
					t.Fatalf("the strict client refused a page after %d: %v", after, err)
				}
				after, done = events[len(events)-1].Seq, d
			}
		})
	}
}

func TestNodeEventsAtTheLastSequenceAnswerEmptyAndUnfinished(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.run(t, nspec("t", 1, cliworker.Codex, "go"))
	total := len(mustEvents(t, h, "t"))
	for _, after := range []int{total, total + 5} {
		rec := n.do("GET", "/turns/t/events", fmt.Sprintf("user=1&after=%d", after), nil, cliworker.IdentityForTest(1))
		var page cliworker.NodeEventsPage
		if err := cliworker.DecodeStrict(strings.NewReader(rec.Body.String()), cliworker.NodeMaxEventsReply, &page); err != nil || len(page.Events) != 0 || page.Done || rec.Body.String() != "{\"events\":[],\"done\":false}\n" {
			t.Errorf("after %d: %d %q %v", after, rec.Code, rec.Body.String(), err)
		}
	}
}

func mustEvents(t *testing.T, h *nodeHarness, id string) []cliworker.Event {
	t.Helper()
	events, _, err := mustTurn(t, h, id).Wait(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestNodeQuietPollAnswersEmptyBeforeTheClientsDeadlineAndACancelledRequestWritesNothing(t *testing.T) {
	restore := cliworker.SetNodePollWaitForTest(150 * time.Millisecond)
	defer restore()
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{SleepMS: 5000})
	h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	seen := 0
	for {
		started := time.Now()
		rec := n.do("GET", "/turns/t/events", fmt.Sprintf("user=1&after=%d", seen), nil, cliworker.IdentityForTest(1))
		var page cliworker.NodeEventsPage
		if rec.Code != 200 || cliworker.DecodeStrict(strings.NewReader(rec.Body.String()), cliworker.NodeMaxEventsReply, &page) != nil || page.Done {
			t.Fatalf("poll: %d %q", rec.Code, rec.Body.String())
		}
		if len(page.Events) == 0 {
			if rec.Body.String() != "{\"events\":[],\"done\":false}\n" || time.Since(started) < 100*time.Millisecond || time.Since(started) > 5*time.Second {
				t.Fatalf("quiet poll: %q after %v", rec.Body.String(), time.Since(started))
			}
			break
		}
		seen += len(page.Events)
	}
	gone, stop := context.WithCancel(t.Context())
	stop()
	req := httptest.NewRequest("GET", "/x", nil).WithContext(gone)
	req.URL.Path, req.URL.RawQuery = "/turns/t/events", fmt.Sprintf("user=1&after=%d", seen)
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	cancelled := httptest.NewRecorder()
	n.handler.ServeHTTP(cancelled, req)
	if cancelled.Body.Len() != 0 {
		t.Errorf("a cancelled poll wrote %q", cancelled.Body.String())
	}
	spec := nspec("late", 1, cliworker.Codex, "go")
	body, _ := json.Marshal(spec)
	start := httptest.NewRequest("POST", "/x", strings.NewReader(string(body))).WithContext(gone)
	start.URL.Path = "/turns"
	start.Header.Set("X-Taskto-Identity", spec.Identity)
	cancelledStart := httptest.NewRecorder()
	n.handler.ServeHTTP(cancelledStart, start)
	if _, err := h.w.NodeTurnOf(nacct(1), "late"); err == nil {
		t.Errorf("a cancelled start started a turn")
	}
	_, _ = h.w.StopNode(nacct(1), "t")
}

func TestNodeRoundTripThroughTheStrictClient(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	a := nacct(1)
	spec := nspec("t", 1, cliworker.Codex, "go")
	if attached, err := n.client.StartNodeTurn(t.Context(), spec); err != nil || attached {
		t.Fatalf("start: %v %v", attached, err)
	}
	if attached, err := n.client.StartNodeTurn(t.Context(), spec); err != nil || !attached {
		t.Fatalf("attach: %v %v", attached, err)
	}
	guard := cliworker.NewNodeEventGuard(cliworker.Codex, "", "", nil)
	after, done := 0, false
	for !done {
		events, d, err := n.client.NodeEvents(t.Context(), a, "t", after, guard)
		if err != nil {
			t.Fatal(err)
		}
		after += len(events)
		done = d
	}
	info, err := n.client.NodeTurn(t.Context(), a, "t")
	if err != nil || !info.Over || info.Conversation != 7 || info.CLI != cliworker.Codex {
		t.Fatalf("info: %+v %v", info, err)
	}
	turns, err := n.client.NodeTurns(t.Context(), a)
	if err != nil || len(turns) != 1 || turns[0].ID != "t" || !turns[0].Over {
		t.Fatalf("list: %v %v", turns, err)
	}
	if over, err := n.client.StopNodeTurn(t.Context(), a, "t"); err != nil || !over {
		t.Fatalf("stop: %v %v", over, err)
	}
	if over, err := n.client.StopNodeTurn(t.Context(), a, "never"); err != nil || !over {
		t.Fatalf("stop of an unknown turn: %v %v", over, err)
	}
	if _, err := n.client.StopNodeTurn(t.Context(), nacct(2), "t"); err == nil {
		t.Fatalf("another account stopped it")
	}
	if qs, err := n.client.NodePermissions(t.Context(), a, 7); err != nil || len(qs) != 0 {
		t.Fatalf("questions: %v %v", qs, err)
	}
	if err := n.client.Answer(t.Context(), a, 7, "nothing", true); err == nil {
		t.Fatalf("an answer to no question")
	}
	late := nspec("t2", 1, cliworker.Codex, "go")
	if _, err := n.client.StopNodeTurn(t.Context(), a, "t2"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.client.StartNodeTurn(t.Context(), late); err == nil {
		t.Fatalf("a stopped turn started")
	}
}

func TestNodeRefusalBodiesCarryCodesAndNoNodePrivateText(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	pairing := h.pairing(t)
	if err := os.WriteFile(filepath.Join(h.work, pairing), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := nspec("t", 1, cliworker.Codex, "go")
	body, _ := json.Marshal(spec)
	rec := n.do("POST", "/turns", "", strings.NewReader(string(body)), spec.Identity)
	if rec.Code < 400 {
		t.Fatalf("a folder that cannot be opened: %d %s", rec.Code, rec.Body.String())
	}
	errorCode(t, rec)
	for _, secret := range []string{pairing, h.work, h.state, filepath.Base(h.work)} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the body holds %q: %s", secret, rec.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Errorf("a refused start paired the node")
	}
}

func TestNodeStartForAnotherNumberNeverBindsTheWorker(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.dirs(t, 2, cliworker.Codex, clitest.Scenario{})
	stranger := nspec("s", 2, cliworker.Codex, "go")
	body, _ := json.Marshal(stranger)
	rec := n.do("POST", "/turns", "", strings.NewReader(string(body)), stranger.Identity)
	if rec.Code != 409 || errorCode(t, rec) != "unknown_account" {
		t.Fatalf("a start for another number: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Fatalf("a refused start paired the node")
	}
	split := nspec("x", 1, cliworker.Codex, "go")
	split.Identity = cliworker.IdentityForTest(2)
	body, _ = json.Marshal(split)
	if rec := n.do("POST", "/turns", "", strings.NewReader(string(body)), cliworker.IdentityForTest(1)); rec.Code != 409 || errorCode(t, rec) != "unknown_account" {
		t.Fatalf("a start whose header and body name different identities: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Fatalf("a refused start paired the node")
	}
	if rec := n.do("GET", "/turns", "user=2", nil, stranger.Identity); rec.Code != 409 || errorCode(t, rec) != "unknown_account" {
		t.Fatalf("a read of another number on an unpaired node: %d %s", rec.Code, rec.Body.String())
	}
	answer := `{"user":2,"conversation":7,"id":"q","allow":true}`
	if rec := n.do("POST", "/permissions/answer", "", strings.NewReader(answer), stranger.Identity); rec.Code != 409 || errorCode(t, rec) != "unknown_account" {
		t.Fatalf("an answer of another number on an unpaired node: %d %s", rec.Code, rec.Body.String())
	}
	owner := nspec("o", 1, cliworker.Codex, "go")
	if _, err := n.client.StartNodeTurn(t.Context(), owner); err != nil {
		t.Fatalf("the owner's first start: %v", err)
	}
	waitDone(t, mustTurn(t, h, "o"), 30*time.Second)
}

func TestNodeStartRefusesInvalidTextInsteadOfChangingThePrompt(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	spec := nspec("t", 1, cliworker.Codex, "AAAA")
	good, _ := json.Marshal(spec)
	bad := strings.Replace(string(good), "AAAA", "A\xffA", 1)
	rec := n.do("POST", "/turns", "", strings.NewReader(bad), spec.Identity)
	if rec.Code != 400 || errorCode(t, rec) != "invalid" {
		t.Fatalf("a prompt with an invalid byte: %d %s", rec.Code, rec.Body.String())
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Fatalf("it started: %v", turns)
	}
}

func TestNodeQuietPollIsBudgetedFromRequestEntryLookupsIncluded(t *testing.T) {
	restore := cliworker.SetNodePollWaitForTest(600 * time.Millisecond)
	defer restore()
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{SleepMS: 20000})
	h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	seen := 0
	for {
		rec := n.do("GET", "/turns/t/events", fmt.Sprintf("user=1&after=%d", seen), nil, cliworker.IdentityForTest(1))
		var page cliworker.NodeEventsPage
		if cliworker.DecodeStrict(strings.NewReader(rec.Body.String()), cliworker.NodeMaxEventsReply, &page) != nil {
			t.Fatal(rec.Body.String())
		}
		if len(page.Events) == 0 {
			break
		}
		seen += len(page.Events)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	restorePause := cliworker.SetStartPauseForTest(func() {
		close(entered)
		<-release
	})
	defer restorePause()
	spec := nspec("held", 1, cliworker.Codex, "go")
	spec.Conversation = 8
	started := make(chan error, 1)
	go func() {
		_, err := h.w.StartNode(spec)
		started <- err
	}()
	<-entered
	go func() {
		time.Sleep(500 * time.Millisecond)
		close(release)
	}()
	began := time.Now()
	n.do("GET", "/turns/t/events", fmt.Sprintf("user=1&after=%d", seen), nil, cliworker.IdentityForTest(1))
	if took := time.Since(began); took > 900*time.Millisecond {
		t.Fatalf("a poll behind a start took %v of a 600ms budget", took)
	}
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	_, _ = h.w.StopNode(nacct(1), "t")
	_, _ = h.w.StopNode(nacct(1), "held")
}

func TestNodeFailureTextNeverCarriesTheHelpersMessage(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	d := h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	if err := os.RemoveAll(d.Config(cliworker.Codex)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.Config(cliworker.Codex), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	var done cliworker.Event
	for _, page := range pagesOf(t, n, "t") {
		done = page.Events[len(page.Events)-1]
	}
	if done.Type != cliworker.EventDone || done.Status != cliworker.StatusFailed || done.Text == "" {
		t.Fatalf("done = %+v", done)
	}
	for _, secret := range []string{h.state, h.work, d.Root, h.pairing(t), "cli-helper"} {
		if strings.Contains(done.Text, secret) {
			t.Errorf("the failure text holds %q: %s", secret, done.Text)
		}
	}
}

func TestNodeRoutesOverHTTP2KeepTheirExactAnswers(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	srv := httptest.NewUnstartedServer(n.handler)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	client := &http.Client{Transport: &http.Transport{Protocols: protocols}}
	t.Cleanup(client.CloseIdleConnections)
	mine := cliworker.IdentityForTest(1)
	type answer struct {
		status int
		allow  string
		body   string
	}
	call := func(method, rawPath, query string, body io.Reader, length int64) answer {
		t.Helper()
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		u.RawPath, u.RawQuery = rawPath, query
		u.Path, _ = url.PathUnescape(rawPath)
		req, err := http.NewRequestWithContext(t.Context(), method, u.String(), body)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = length
		req.Header.Set("X-Taskto-Identity", mine)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.ProtoMajor != 2 {
			t.Fatalf("%s %s went over HTTP/%d", method, rawPath, resp.ProtoMajor)
		}
		return answer{resp.StatusCode, resp.Header.Get("Allow"), string(raw)}
	}
	if got := call("GET", "/turns", "user=1", nil, 0); got.status != 200 || got.body != "{\"turns\":[]}\n" {
		t.Errorf("a bodyless GET: %+v", got)
	}
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("streamed"))
		_ = pw.Close()
	}()
	if got := call("GET", "/turns", "user=1", pr, -1); got.status != 200 || got.body != "{\"turns\":[]}\n" {
		t.Errorf("a GET with a streamed body: %+v", got)
	}
	if got := call("HEAD", "/turns", "user=1", nil, 0); got.status != 405 || got.allow != "GET, POST" || got.body != "" {
		t.Errorf("HEAD: %+v", got)
	}
	for _, rawPath := range []string{"/turns/t%2Fevents", "/turns/%2e%2e/events", "/turns/t%2Fstop"} {
		if got := call("GET", rawPath, "user=1&after=0", nil, 0); got.status != 404 || !strings.Contains(got.body, `"code":"not_found"`) {
			t.Errorf("%s: %+v", rawPath, got)
		}
	}
	if got := call("POST", "/turns/t%2Fstop", "user=1", nil, 0); got.status != 404 || !strings.Contains(got.body, `"code":"not_found"`) {
		t.Errorf("an encoded slash in a stop: %+v", got)
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Errorf("%v", turns)
	}
}

func TestNodeStartRefusesAnyQueryAndStartsNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	spec := nspec("t", 1, cliworker.Codex, "go")
	good, _ := json.Marshal(spec)
	for _, q := range []string{"extra=1", "user=1", "%zz"} {
		rec := n.do("POST", "/turns", q, strings.NewReader(string(good)), spec.Identity)
		if rec.Code != 400 || errorCode(t, rec) != "invalid" {
			t.Errorf("start with query %q: %d %s", q, rec.Code, rec.Body.String())
		}
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 0 {
		t.Fatalf("a start with a query made a turn: %v", turns)
	}
	if rec := n.do("POST", "/turns", "", strings.NewReader(string(good)), spec.Identity); rec.Code != 200 {
		t.Fatalf("the good start: %d %s", rec.Code, rec.Body.String())
	}
	waitDone(t, mustTurn(t, h, "t"), 30*time.Second)
}

func TestNodeAnswerRefusesAnyQueryAndKeepsTheQuestion(t *testing.T) {
	n := newNodeAPI(t, newNode(t, nil))
	a := startWaiting(t, n)
	q := nodeQuestion(t, n.h, 1)
	body := fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":true}`, q.ID)
	for _, query := range []string{"extra=1", "user=1", "%zz"} {
		rec := n.do("POST", "/permissions/answer", query, strings.NewReader(body), a.Identity)
		if rec.Code != 400 || errorCode(t, rec) != "invalid" {
			t.Errorf("answer with query %q: %d %s", query, rec.Code, rec.Body.String())
		}
	}
	if qs, _ := n.h.w.NodeQuestions(a, 7); len(qs) != 1 {
		t.Fatalf("an answer with a query consumed the question: %v", qs)
	}
	if err := n.client.Answer(t.Context(), a, 7, q.ID, false); err != nil {
		t.Fatal(err)
	}
	waitDone(t, mustTurn(t, n.h, "t"), 30*time.Second)
}

func startRequest(t *testing.T, ctx context.Context, spec cliworker.NodeTurnSpec) *http.Request {
	t.Helper()
	body, _ := json.Marshal(spec)
	req := httptest.NewRequest("POST", "/x", strings.NewReader(string(body))).WithContext(ctx)
	req.URL.Path = "/turns"
	req.Header.Set("X-Taskto-Identity", spec.Identity)
	return req
}

func TestNodeCancelledStartLaunchesNothingWhateverItWaitedOn(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	entered, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	restore := cliworker.SetStartPauseForTest(func() {
		if once.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	})
	defer restore()
	first := make(chan struct{})
	go func() {
		defer close(first)
		_, _ = h.w.StartNode(nspec("held", 1, cliworker.Codex, "go"))
	}()
	<-entered
	gone, stop := context.WithCancel(t.Context())
	waited := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		n.handler.ServeHTTP(rec, startRequest(t, gone, nspec("late", 1, cliworker.Codex, "go")))
		waited <- rec
	}()
	time.Sleep(100 * time.Millisecond)
	stop()
	select {
	case rec := <-waited:
		if rec.Body.Len() != 0 {
			t.Errorf("a cancelled start wrote %q", rec.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a cancelled start kept waiting for the pairing lock")
	}
	unblock.Do(func() { close(release) })
	<-first
	waitDone(t, mustTurn(t, h, "held"), 30*time.Second)
	if _, err := h.w.NodeTurnOf(nacct(1), "late"); err == nil {
		t.Fatal("a start cancelled while it waited for the lock launched a turn")
	}
	if turns, _ := h.w.NodeTurnList(nacct(1)); len(turns) != 1 {
		t.Fatalf("turns after the cancelled start: %v", turns)
	}
}

func TestNodeStartCancelledBeforePublicationLaunchesNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	gone, stop := context.WithCancel(t.Context())
	restore := cliworker.SetStartPauseForTest(stop)
	defer restore()
	rec := httptest.NewRecorder()
	n.handler.ServeHTTP(rec, startRequest(t, gone, nspec("late", 1, cliworker.Codex, "go")))
	if rec.Body.Len() != 0 {
		t.Errorf("a cancelled start wrote %q", rec.Body.String())
	}
	if _, err := h.w.NodeTurnOf(nacct(1), "late"); err == nil {
		t.Fatal("a start cancelled before it published launched a turn")
	}
}

func TestNodePollBehindALongStartStillAnswersWithinItsBudget(t *testing.T) {
	restore := cliworker.SetNodePollWaitForTest(300 * time.Millisecond)
	defer restore()
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{SleepMS: 20000})
	h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	seen := 0
	for {
		rec := n.do("GET", "/turns/t/events", fmt.Sprintf("user=1&after=%d", seen), nil, cliworker.IdentityForTest(1))
		var page cliworker.NodeEventsPage
		if cliworker.DecodeStrict(strings.NewReader(rec.Body.String()), cliworker.NodeMaxEventsReply, &page) != nil {
			t.Fatal(rec.Body.String())
		}
		if len(page.Events) == 0 {
			break
		}
		seen += len(page.Events)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	restorePause := cliworker.SetStartPauseForTest(func() {
		if once.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	})
	defer restorePause()
	started := make(chan error, 1)
	go func() {
		held := nspec("held", 1, cliworker.Codex, "go")
		held.Conversation = 8
		_, err := h.w.StartNode(held)
		started <- err
	}()
	<-entered
	began := time.Now()
	polled := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		polled <- n.do("GET", "/turns/t/events", fmt.Sprintf("user=1&after=%d", seen), nil, cliworker.IdentityForTest(1))
	}()
	var rec *httptest.ResponseRecorder
	select {
	case rec = <-polled:
	case <-time.After(2 * time.Second):
		unblock.Do(func() { close(release) })
		<-polled
		if err := <-started; err != nil {
			t.Error(err)
		}
		t.Fatal("a poll behind a start that held the lock outlived its 300ms budget")
	}
	if took := time.Since(began); took > 900*time.Millisecond {
		t.Fatalf("a poll behind a start that held the lock took %v of a 300ms budget", took)
	}
	unblock.Do(func() { close(release) })
	if rec.Code != 200 || rec.Body.String() != "{\"events\":[],\"done\":false}\n" {
		t.Fatalf("poll behind a start: %d %q", rec.Code, rec.Body.String())
	}
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	_, _ = h.w.StopNode(nacct(1), "t")
	_, _ = h.w.StopNode(nacct(1), "held")
}

func TestNodeCancelledPollWritesNothingEvenWhenEventsAreReady(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.run(t, nspec("t", 1, cliworker.Codex, "go"))
	gone, stop := context.WithCancel(t.Context())
	stop()
	req := httptest.NewRequest("GET", "/x", nil).WithContext(gone)
	req.URL.Path, req.URL.RawQuery = "/turns/t/events", "user=1&after=0"
	req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
	rec := httptest.NewRecorder()
	n.handler.ServeHTTP(rec, req)
	if rec.Body.Len() != 0 {
		t.Fatalf("a cancelled poll wrote %q", rec.Body.String())
	}
}

func allEvents(t *testing.T, n *nodeAPI, id string) []cliworker.Event {
	t.Helper()
	var events []cliworker.Event
	for _, page := range pagesOf(t, n, id) {
		events = append(events, page.Events...)
	}
	return events
}

func TestNodeLaunchFailureTextNeverCarriesTheHelpersPath(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "helper-that-is-gone")
	h := newNode(t, func(_ *cliworker.NodeMode, cfg *cliworker.Config) { cfg.Helper = gone })
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	var done cliworker.Event
	for _, e := range allEvents(t, n, "t") {
		if e.Type == cliworker.EventDone {
			done = e
		}
	}
	if done.Status != cliworker.StatusFailed || done.Text == "" {
		t.Fatalf("done = %+v", done)
	}
	if strings.Contains(done.Text, gone) || strings.Contains(done.Text, filepath.Base(gone)) {
		t.Errorf("the failure text holds the helper's path: %s", done.Text)
	}
}

func TestNodeHelperMessageNeverBecomesALoginEvent(t *testing.T) {
	state := filepath.Join(t.TempDir(), "not logged in")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	h := newNodeAt(t, state, t.TempDir(), nil)
	n := newNodeAPI(t, h)
	d := h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	if err := os.RemoveAll(d.Config(cliworker.Codex)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.Config(cliworker.Codex), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	for _, e := range allEvents(t, n, "t") {
		if e.Type == cliworker.EventLoginRequired || strings.Contains(e.Text, "not logged in") || strings.Contains(e.Text, "cli-helper") {
			t.Errorf("an event carries the helper's message: %+v", e)
		}
	}
}

func TestNodeAnswerReachesTheWorkerWithItsVerdictAsAnEmpty204(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprintf("allow=%v", allow), func(t *testing.T) {
			n := newNodeAPI(t, newNode(t, nil))
			a := startWaiting(t, n)
			q := nodeQuestion(t, n.h, 1)
			body := fmt.Sprintf(`{"user":1,"conversation":7,"id":%q,"allow":%v}`, q.ID, allow)
			rec := n.do("POST", "/permissions/answer", "", strings.NewReader(body), a.Identity)
			if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
				t.Fatalf("answer: %d %q", rec.Code, rec.Body.String())
			}
			done := last(waitDone(t, mustTurn(t, n.h, "t"), 30*time.Second))
			if ran := toolOutcome(done.Text) == "ran"; ran != allow {
				t.Fatalf("allow=%v but the tool's outcome was %q", allow, toolOutcome(done.Text))
			}
		})
	}
}

func TestNodeOtherNumberWithThePairedIdentityIsRefusedOnAFreshWorker(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	mine := cliworker.IdentityForTest(1)
	number := nspec("s", 2, cliworker.Codex, "go")
	number.Identity = mine
	body, _ := json.Marshal(number)
	checks := map[string]*httptest.ResponseRecorder{
		"start":  n.do("POST", "/turns", "", strings.NewReader(string(body)), mine),
		"list":   n.do("GET", "/turns", "user=2", nil, mine),
		"info":   n.do("GET", "/turns/s", "user=2", nil, mine),
		"events": n.do("GET", "/turns/s/events", "user=2&after=0", nil, mine),
		"stop":   n.do("POST", "/turns/s/stop", "user=2", nil, mine),
		"asked":  n.do("GET", "/permissions", "user=2&conversation=7", nil, mine),
		"answer": n.do("POST", "/permissions/answer", "", strings.NewReader(`{"user":2,"conversation":7,"id":"q","allow":true}`), mine),
	}
	for name, rec := range checks {
		if rec.Code != 409 || errorCode(t, rec) != "unknown_account" {
			t.Errorf("%s for another number under the paired identity: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); err == nil {
		t.Errorf("a refused request paired the node")
	}
	if _, err := n.client.StartNodeTurn(t.Context(), nspec("o", 1, cliworker.Codex, "go")); err != nil {
		t.Fatalf("the owner's first start: %v", err)
	}
	waitDone(t, mustTurn(t, h, "o"), 30*time.Second)
}

func TestNodeStartCancelledDuringTheFirstPairingLaunchesNothing(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	gone, stop := context.WithCancel(t.Context())
	restore := cliworker.SetFaultForTest(func(op, path string) error {
		if op == "filesync" && filepath.Base(path) == "identity" {
			stop()
		}
		return nil
	})
	defer restore()
	rec := httptest.NewRecorder()
	n.handler.ServeHTTP(rec, startRequest(t, gone, nspec("late", 1, cliworker.Codex, "go")))
	if rec.Body.Len() != 0 {
		t.Errorf("a cancelled start wrote %q", rec.Body.String())
	}
	if _, err := h.w.NodeTurnOf(nacct(1), "late"); err == nil {
		t.Fatal("a start cancelled while the first pairing was written launched a turn")
	}
}

func TestNodeStartCancelledBeforeItLocksOpensNoFolder(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	gone, stop := context.WithCancel(t.Context())
	stop()
	for i := 0; i < 20; i++ {
		if _, err := h.w.StartNodeContext(gone, nspec("late", 1, cliworker.Codex, "go")); err == nil {
			t.Fatal("a cancelled start was accepted")
		}
	}
	entries, err := os.ReadDir(h.work)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a cancelled start opened a folder in the work directory: %v", entries)
	}
}

func TestNodeCancelledWaitersLeaveNothingQueuedOnThePairingLock(t *testing.T) {
	h := newNode(t, nil)
	n := newNodeAPI(t, h)
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
	h.run(t, nspec("t", 1, cliworker.Codex, "go"))
	entered, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	var unblock sync.Once
	defer unblock.Do(func() { close(release) })
	restore := cliworker.SetStartPauseForTest(func() {
		if once.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	})
	defer restore()
	held := make(chan struct{})
	go func() {
		defer close(held)
		_, _ = h.w.StartNode(nspec("held", 1, cliworker.Codex, "go"))
	}()
	<-entered
	before := runtime.NumGoroutine()
	for i := 0; i < 12; i++ {
		gone, stop := context.WithCancel(t.Context())
		req := httptest.NewRequest("GET", "/x", nil).WithContext(gone)
		req.URL.Path, req.URL.RawQuery = "/turns/t/events", "user=1&after=0"
		req.Header.Set("X-Taskto-Identity", cliworker.IdentityForTest(1))
		done := make(chan struct{})
		go func() {
			n.handler.ServeHTTP(httptest.NewRecorder(), req)
			close(done)
		}()
		time.Sleep(5 * time.Millisecond)
		stop()
		<-done
	}
	time.Sleep(100 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("cancelled requests left goroutines queued on the pairing lock: %d before, %d after", before, after)
	}
	unblock.Do(func() { close(release) })
	<-held
}

func TestNodeRepeatedKeysAreInvalidWhateverTheAccount(t *testing.T) {
	n := newNodeAPI(t, newNode(t, nil))
	a := startWaiting(t, n)
	mine := a.Identity
	for _, user := range []string{"1", "2"} {
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"events":    n.do("GET", "/turns/t/events", "user="+user+"&after=0&after=0", nil, mine),
			"questions": n.do("GET", "/permissions", "user="+user+"&conversation=7&conversation=7", nil, mine),
		} {
			if rec.Code != 400 || errorCode(t, rec) != "invalid" {
				t.Errorf("%s with a repeated key under user %s: %d %s", name, user, rec.Code, rec.Body.String())
			}
		}
	}
}
