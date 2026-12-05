package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const goodMessage = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

var (
	goodTurn     = strings.Join([]string{"tt", "m1"}, "") + "." + strings.Join([]string{"abc", "DEF_9.x"}, "-")
	goodApproval = "na_" + strings.Repeat("0a", 16)
)

type seenRequest struct {
	method, path, query, host string
	header                    http.Header
	body                      []byte
}

type relayServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []seenRequest
}

func newRelayServer(t *testing.T, handle http.HandlerFunc) *relayServer {
	t.Helper()
	s := &relayServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		s.mu.Lock()
		s.seen = append(s.seen, seenRequest{method: req.Method, path: req.URL.Path, query: req.URL.RawQuery, host: req.Host, header: req.Header.Clone(), body: body})
		s.mu.Unlock()
		if handle == nil {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		handle(w, req)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *relayServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}

func (s *relayServer) last() seenRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[len(s.seen)-1]
}

func (s *relayServer) waitCount(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("the server saw %d requests, want %d", s.count(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type liveRecord struct {
	mu    sync.Mutex
	rec   gateRecord
	state recordState
}

func (l *liveRecord) load() (gateRecord, recordState) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rec, l.state
}

func (l *liveRecord) set(rec gateRecord, state recordState) {
	l.mu.Lock()
	l.rec, l.state = rec, state
	l.mu.Unlock()
}

type relayRig struct {
	*gateRig
	live *liveRecord
	id   uint32
}

func pairedAt(server string) gateRecord {
	return gateRecord{credential: testCredential(), server: server, account: testAccount}
}

func startRelayRig(t *testing.T, server string, tune func(*gateRelay)) *relayRig {
	t.Helper()
	r := newGateRig(t, time.Hour, linkLimits{})
	live := &liveRecord{rec: pairedAt(server), state: recordPaired}
	r.records = live.load
	relay := productionGateRelay(live.load)
	relay.post, relay.poll = 3*time.Second, 3*time.Second
	if tune != nil {
		tune(relay)
	}
	r.tunnel.relay = relay
	r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	return &relayRig{gateRig: r, live: live}
}

func (r *relayRig) call(op byte, body []byte) (byte, []byte) {
	r.t.Helper()
	r.id++
	r.ask(r.id, op, body)
	f := r.wantFrame(frameReply, r.id)
	return f.payload[0], f.payload[1:]
}

func (r *relayRig) wantFailed(op byte, body []byte) {
	r.t.Helper()
	if status, payload := r.call(op, body); status != statusFailed || len(payload) != 0 {
		r.t.Fatalf("status %d payload %q, want failed", status, payload)
	}
}

func (r *relayRig) wantReply(op byte, body []byte, httpStatus int, want string) {
	r.t.Helper()
	status, payload := r.call(op, body)
	if status != statusOK {
		r.t.Fatalf("status %d, want ok", status)
	}
	reply, err := decodeRelayReply(payload)
	if err != nil || reply.Status != httpStatus || string(reply.Body) != want {
		r.t.Fatalf("got %+v %v, want %d %q", reply, err, httpStatus, want)
	}
}

func mustMCP(t *testing.T, approval, message string) []byte {
	t.Helper()
	body, err := encodeMCPBody(goodTurn, approval, []byte(message))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func mustPoll(t *testing.T) []byte {
	t.Helper()
	body, err := encodePollBody(goodTurn, goodApproval)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestTheProductionRelayHasExactlyTheTwoOperations(t *testing.T) {
	table := productionGateRelay(nil).operations(func() gatePin { return gatePin{} })
	if len(table) != 2 || table[relayOpMCP] == nil || table[relayOpApproval] == nil || relayOpMCP != 1 || relayOpApproval != 2 {
		t.Fatalf("the table is %v", table)
	}
}

func TestEveryOperationByteButTheTwoIsUnsupportedAndTheServerSeesOnlyTheTwo(t *testing.T) {
	server := newRelayServer(t, nil)
	r := startRelayRig(t, server.URL, nil)
	for op := 0; op < 256; op++ {
		body := []byte("junk")
		switch byte(op) {
		case relayOpMCP:
			body = mustMCP(t, "", goodMessage)
		case relayOpApproval:
			body = mustPoll(t)
		}
		status, _ := r.call(byte(op), body)
		want := statusUnsupported
		if op == int(relayOpMCP) || op == int(relayOpApproval) {
			want = statusOK
		}
		if status != want {
			t.Fatalf("operation %d: status %d, want %d", op, status, want)
		}
	}
	if server.count() != 2 {
		t.Fatalf("the server saw %d requests", server.count())
	}
	r.wantNoFrame()
}

func TestTheRelayRequestsAreBuiltFromTypedFieldsOnly(t *testing.T) {
	cases := map[string]struct {
		op       byte
		body     []byte
		path     string
		approval string
		sent     string
	}{
		"a post":                   {relayOpMCP, mustMCP(t, "", goodMessage), "/node/mcp", "", goodMessage},
		"a post with an approval":  {relayOpMCP, mustMCP(t, goodApproval, goodMessage), "/node/mcp", goodApproval, goodMessage},
		"a post with white space":  {relayOpMCP, mustMCP(t, "", " \n"+goodMessage+"\t"), "/node/mcp", "", " \n" + goodMessage + "\t"},
		"an approval poll":         {relayOpApproval, mustPoll(t), "/node/mcp/approvals/" + goodApproval, "", ""},
		"a post to a slashed base": {relayOpMCP, mustMCP(t, "", goodMessage), "/node/mcp", "", goodMessage},
	}
	allowed := map[string]bool{"Authorization": true, "Content-Type": true, "Accept": true, "X-Taskto-Tools-Token": true, "X-Taskto-Approval": true, "User-Agent": true, "Content-Length": true, "Accept-Encoding": true}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			server := newRelayServer(t, nil)
			base := server.URL
			if strings.Contains(name, "slashed") {
				base += "/"
			}
			r := startRelayRig(t, base, nil)
			r.wantReply(c.op, c.body, 200, `{"ok":true}`)
			got := server.last()
			if got.method != http.MethodPost || got.path != c.path || got.query != "" || got.host != strings.TrimPrefix(server.URL, "http://") {
				t.Fatalf("got %+v", got)
			}
			for name := range got.header {
				if !allowed[name] {
					t.Fatalf("an unexpected header %s", name)
				}
			}
			if got.header.Get("Authorization") != "Bearer "+testCredential() || got.header.Get("X-Taskto-Tools-Token") != goodTurn ||
				got.header.Get("Content-Type") != "application/json" || got.header.Get("Accept") != "application/json" ||
				got.header.Get("X-Taskto-Approval") != c.approval || string(got.body) != c.sent {
				t.Fatalf("got %+v", got)
			}
			if _, has := got.header["X-Taskto-Approval"]; has != (c.approval != "") {
				t.Fatal("the approval header does not match")
			}
		})
	}
}

func TestAPollNeverSendsAnApprovalHeaderOrABody(t *testing.T) {
	server := newRelayServer(t, nil)
	r := startRelayRig(t, server.URL, nil)
	r.wantReply(relayOpApproval, mustPoll(t), 200, `{"ok":true}`)
	if got := server.last(); len(got.body) != 0 || got.header.Get("X-Taskto-Approval") != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestTheCredentialIsInNoByteTheNodeReceivesAndNoResponseHeaderCrosses(t *testing.T) {
	server := newRelayServer(t, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Set-Cookie", "session=abc")
		w.Header().Set("X-Reflect", req.Header.Get("Authorization"))
		w.Header().Set("Location", "https://elsewhere.example/")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	r := startRelayRig(t, server.URL, nil)
	status, payload := r.call(relayOpMCP, mustMCP(t, "", goodMessage))
	if status != statusOK || !bytes.Equal(payload, encodeRelayReply(200, []byte(`{"ok":true}`))) {
		t.Fatalf("status %d payload %q", status, payload)
	}
	r.wantNoFrame()
}

func TestAResponseBodyThatReflectsTheCredentialIsFailedWhateverItsStatus(t *testing.T) {
	for _, code := range []int{200, 409, 500} {
		server := newRelayServer(t, func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"seen": req.Header.Get("Authorization")})
		})
		r := startRelayRig(t, server.URL, nil)
		r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
		r.wantFailed(relayOpApproval, mustPoll(t))
	}
}

func TestAResponseBodyThatReflectsTheTurnsTokenIsFailedWhateverItsStatus(t *testing.T) {
	for _, code := range []int{200, 409, 500} {
		server := newRelayServer(t, func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]string{"seen": req.Header.Get(toolsTurnHeader)})
		})
		r := startRelayRig(t, server.URL, nil)
		r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
		r.wantFailed(relayOpApproval, mustPoll(t))
	}
}

func TestAnOrdinaryRefusalWithAnApprovalIdCrossesIntact(t *testing.T) {
	refusal := `{"error":"ask","code":"node_tool_approval_required","params":{"approval":"` + goodApproval + `"}}`
	server := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(refusal))
	})
	r := startRelayRig(t, server.URL, nil)
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 409, refusal)
}

func TestTheGateActsOnlyForTheRecordThatMatchesItsPin(t *testing.T) {
	other := newRelayServer(t, nil)
	cases := map[string]struct {
		rec   func(gateRecord) gateRecord
		state recordState
	}{
		"another user":     {func(g gateRecord) gateRecord { g.account.User++; return g }, recordPaired},
		"another identity": {func(g gateRecord) gateRecord { g.account.Identity = strings.Repeat("f", 32); return g }, recordPaired},
		"another origin":   {func(g gateRecord) gateRecord { g.server = other.URL; return g }, recordPaired},
		"unpaired":         {func(g gateRecord) gateRecord { return g }, recordUnpaired},
		"busy":             {func(g gateRecord) gateRecord { return g }, recordBusy},
		"unknown":          {func(g gateRecord) gateRecord { return g }, recordUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			server := newRelayServer(t, nil)
			r := startRelayRig(t, server.URL, nil)
			r.live.set(c.rec(pairedAt(server.URL)), c.state)
			r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
			r.wantFailed(relayOpApproval, mustPoll(t))
			if server.count() != 0 || other.count() != 0 {
				t.Fatalf("requests were made: %d and %d", server.count(), other.count())
			}
		})
	}
}

func TestACredentialRewrittenOnTheSameOriginIsReadFreshForTheNextCall(t *testing.T) {
	server := newRelayServer(t, nil)
	r := startRelayRig(t, server.URL, nil)
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, `{"ok":true}`)
	renewed := pairedAt(server.URL)
	renewed.credential = strings.Repeat("A", pairCredentialLength)
	r.live.set(renewed, recordPaired)
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, `{"ok":true}`)
	if got := server.last().header.Get("Authorization"); got != "Bearer "+renewed.credential {
		t.Fatalf("got %q", got)
	}
}

func TestARecordOnAnotherOriginEndsTheLinkAtTheNextDialBeforeAnyCall(t *testing.T) {
	r := newGateRig(t, time.Hour, linkLimits{})
	var loads atomic.Int32
	r.records = func() (gateRecord, recordState) {
		rec := pairedAt("https://taskto.example")
		if loads.Add(1) > 1 {
			rec.server = "https://another.example"
		}
		return rec, recordPaired
	}
	first := r.offer()
	r.start()
	r.takePin()
	r.wantFrame(frameOpen, 1)
	_ = first.Close()
	r.wantFrame(frameClose, 1)
	if err := r.wantEnd(); !errors.Is(err, errGateAccountChanged) {
		t.Fatalf("got %v", err)
	}
	if r.dialed.Load() != 1 {
		t.Fatalf("the gate dialled %d times", r.dialed.Load())
	}
}

func TestABodyThatIsNotWellFormedIsFailedAndMakesNoRequest(t *testing.T) {
	head := func(token string) []byte {
		return append([]byte{byte(len(token) >> 8 & math.MaxUint8), byte(len(token) & math.MaxUint8)}, token...)
	}
	post := func(token string, approvalLen int, approval, message string) []byte {
		return append(append(head(token), byte(approvalLen&math.MaxUint8)), append([]byte(approval), message...)...)
	}
	poll := func(token, approval string) []byte { return append(head(token), approval...) }
	longToken := strings.Repeat("a", relayTokenMax+1)
	posts := map[string][]byte{
		"empty":                         nil,
		"one byte":                      {0},
		"a token cut short":             {0, 5, 'a', 'b'},
		"no token":                      post("", 0, "", goodMessage),
		"a token over the limit":        post(longToken, 0, "", goodMessage),
		"a token with a space":          post("a b", 0, "", goodMessage),
		"a token with a newline":        post("a\r\nX-Evil: 1", 0, "", goodMessage),
		"a token with a slash":          post("a/b", 0, "", goodMessage),
		"no approval byte":              head(goodTurn),
		"an approval of 3":              post(goodTurn, 3, "na_", goodMessage),
		"a wrong prefix":                post(goodTurn, 35, "xx_"+goodApproval[3:], goodMessage),
		"upper case hex":                post(goodTurn, 35, strings.ToUpper(goodApproval), goodMessage),
		"an approval cut short":         post(goodTurn, 35, goodApproval[:10], ""),
		"an empty message":              post(goodTurn, 0, "", ""),
		"white space only":              post(goodTurn, 0, "", " \n"),
		"an array":                      post(goodTurn, 0, "", "[]"),
		"a string":                      post(goodTurn, 0, "", `"x"`),
		"an unclosed object":            post(goodTurn, 0, "", "{"),
		"two values":                    post(goodTurn, 0, "", "{}{}"),
		"trailing text":                 post(goodTurn, 0, "", "{} x"),
		"invalid UTF-8":                 post(goodTurn, 0, "", "{\"a\":\"\xff\"}"),
		"an approval and a cut message": post(goodTurn, 35, goodApproval, "{"),
		"a batch":                       post(goodTurn, 0, "", `[{"a":1}]`),
		"text before the object":        post(goodTurn, 0, "", "x{}"),
		"an object cut by a null":       post(goodTurn, 0, "", "{}\x00"),
	}
	polls := map[string][]byte{
		"empty":                  nil,
		"no approval":            head(goodTurn),
		"an approval of 34":      poll(goodTurn, goodApproval[:34]),
		"trailing bytes":         poll(goodTurn, goodApproval+"x"),
		"a path in the approval": poll(goodTurn, "na_"+strings.Repeat("0", 29)+"/.."),
		"upper case hex":         poll(goodTurn, strings.ToUpper(goodApproval)),
		"a bad token":            poll("a b", goodApproval),
		"a long token":           poll(longToken, goodApproval),
		"a token cut short":      {0, 9, 'a'},
	}
	server := newRelayServer(t, nil)
	r := startRelayRig(t, server.URL, nil)
	for name, body := range posts {
		if status, _ := r.call(relayOpMCP, body); status != statusFailed {
			t.Fatalf("post %s: status %d", name, status)
		}
	}
	for name, body := range polls {
		if status, _ := r.call(relayOpApproval, body); status != statusFailed {
			t.Fatalf("poll %s: status %d", name, status)
		}
	}
	if server.count() != 0 {
		t.Fatalf("%d requests were made", server.count())
	}
}

func TestARedirectIsNotFollowedAndNothingIsSentToItsTarget(t *testing.T) {
	target := newRelayServer(t, nil)
	cases := map[string]string{
		"to another origin":  target.URL + "/node/mcp",
		"to the same origin": "/again",
	}
	for name, location := range cases {
		t.Run(name, func(t *testing.T) {
			server := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusTemporaryRedirect)
			})
			r := startRelayRig(t, server.URL, nil)
			r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
			r.wantFailed(relayOpApproval, mustPoll(t))
			if target.count() != 0 || server.count() != 2 {
				t.Fatalf("the target saw %d and the server %d", target.count(), server.count())
			}
		})
	}
}

func TestOnlyFinalStatusesOf200To299And400To599Cross(t *testing.T) {
	for code, ok := range map[int]bool{200: true, 202: true, 204: true, 299: true, 400: true, 404: true, 409: true, 503: true, 599: true, 301: false, 304: false, 307: false} {
		server := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
		r := startRelayRig(t, server.URL, nil)
		if ok {
			r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), code, "")
		} else {
			r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
		}
	}
}

func TestAnInterimStatusIsNotTheAnswerButAFinalSwitchingStatusIsRefused(t *testing.T) {
	early := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		_, _ = w.Write([]byte("done"))
	})
	r := startRelayRig(t, early.URL, nil)
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, "done")
	switching := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n"))
		_ = c.Close()
	})
	r = startRelayRig(t, switching.URL, nil)
	r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
}

func TestTheReplyCapIsExactAndAnEndlessBodyIsCut(t *testing.T) {
	for name, size := range map[string]int{"at the cap": relayReplyLimit, "one over": relayReplyLimit + 1} {
		t.Run(name, func(t *testing.T) {
			server := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(bytes.Repeat([]byte("x"), size))
			})
			r := startRelayRig(t, server.URL, nil)
			if size <= relayReplyLimit {
				r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, strings.Repeat("x", size))
				return
			}
			r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
		})
	}
	endless := newRelayServer(t, func(w http.ResponseWriter, req *http.Request) {
		chunk := bytes.Repeat([]byte("y"), 1024)
		for req.Context().Err() == nil {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	})
	r := startRelayRig(t, endless.URL, nil)
	started := time.Now()
	r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
	if time.Since(started) > time.Second {
		t.Fatalf("the endless body was read for %v", time.Since(started))
	}
}

func TestTheClientsOwnTimeoutDoesNotCutACallThatIsStillWithinItsLimit(t *testing.T) {
	server := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("slow"))
	})
	r := startRelayRig(t, server.URL, func(g *gateRelay) { g.loopback = pairLoopbackPolicy.Client(50 * time.Millisecond) })
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, "slow")
}

func TestAnErrorsTextNeverCrosses(t *testing.T) {
	server := newRelayServer(t, nil)
	r := startRelayRig(t, server.URL, nil)
	r.live.set(pairedAt(server.URL), recordUnpaired)
	status, payload := r.call(relayOpMCP, mustMCP(t, "", goodMessage))
	if status != statusFailed || len(payload) != 0 {
		t.Fatalf("status %d payload %q", status, payload)
	}
}

func TestTheWholeExchangeIsBoundedAndAFailedCallFreesItsSlot(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"no answer": func(_ http.ResponseWriter, req *http.Request) { <-req.Context().Done() },
		"a stalled body": func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("abc"))
			w.(http.Flusher).Flush()
			<-req.Context().Done()
		},
		"a body that ends early": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("abc"))
			w.(http.Flusher).Flush()
			c, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = c.Close()
			}
		},
	}
	for name, handle := range cases {
		for op, body := range map[byte][]byte{relayOpMCP: mustMCP(t, "", goodMessage), relayOpApproval: mustPoll(t)} {
			t.Run(name, func(t *testing.T) {
				var hang atomic.Bool
				hang.Store(true)
				server := newRelayServer(t, func(w http.ResponseWriter, req *http.Request) {
					if hang.Load() {
						handle(w, req)
						return
					}
					_, _ = w.Write([]byte("fine"))
				})
				r := startRelayRig(t, server.URL, func(g *gateRelay) { g.post, g.poll = 150*time.Millisecond, 150*time.Millisecond })
				started := time.Now()
				for range 5 {
					r.wantFailed(op, body)
				}
				if time.Since(started) > 4*time.Second {
					t.Fatalf("five failed calls took %v", time.Since(started))
				}
				hang.Store(false)
				r.wantReply(op, body, 200, "fine")
			})
		}
	}
}

func TestADroppedReplyIsNotRetriedByTheGate(t *testing.T) {
	var calls atomic.Int32
	server := newRelayServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte("first"))
			return
		}
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = c.Close()
		}
	})
	r := startRelayRig(t, server.URL, nil)
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, "first")
	r.wantFailed(relayOpMCP, mustMCP(t, "", goodMessage))
	time.Sleep(300 * time.Millisecond)
	if server.count() != 2 {
		t.Fatalf("the server saw %d posts", server.count())
	}
}

func TestAtMostFourServerCallsRunAndTheFifthIsBusyWhileAnUnknownByteIsUnsupported(t *testing.T) {
	release := make(chan struct{})
	server := newRelayServer(t, func(_ http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	r := startRelayRig(t, server.URL, func(g *gateRelay) { g.post = 20 * time.Second })
	for id := uint32(1); id <= 4; id++ {
		r.ask(id, relayOpMCP, mustMCP(t, "", goodMessage))
	}
	server.waitCount(t, 4)
	r.ask(5, relayOpMCP, mustMCP(t, "", goodMessage))
	r.wantReply5(statusBusy)
	r.ask(6, 9, nil)
	if f := r.wantFrame(frameReply, 6); !bytes.Equal(f.payload, []byte{statusUnsupported}) {
		t.Fatalf("an unknown byte on a full gate answered %v", f.payload)
	}
	if server.count() != 4 {
		t.Fatalf("the server saw %d", server.count())
	}
	close(release)
	for range 4 {
		r.wantFrameKind(frameReply)
	}
	r.id = 6
	r.wantReply(relayOpMCP, mustMCP(t, "", goodMessage), 200, "")
}

func (r *relayRig) wantReply5(status byte) {
	r.t.Helper()
	if f := r.wantFrame(frameReply, 5); f.payload[0] != status {
		r.t.Fatalf("status %d, want %d", f.payload[0], status)
	}
}

func TestTheLinkEndingCancelsACallInFlightAndTheGateJoinsItsWorkers(t *testing.T) {
	cancelled := make(chan struct{})
	server := newRelayServer(t, func(_ http.ResponseWriter, req *http.Request) {
		<-req.Context().Done()
		close(cancelled)
	})
	r := startRelayRig(t, server.URL, func(g *gateRelay) { g.post = 30 * time.Second })
	r.ask(1, relayOpMCP, mustMCP(t, "", goodMessage))
	server.waitCount(t, 1)
	_ = r.node.Close()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the server's call was not cancelled")
	}
	_ = r.wantEnd()
}

func TestTheGateDoesNotReturnBeforeAnAdmittedOperationHasEnded(t *testing.T) {
	started := make(chan struct{}, 1)
	var finished atomic.Bool
	r, _ := startRequestRig(t, gateOperations{1: func(ctx context.Context, _ []byte) ([]byte, error) {
		started <- struct{}{}
		<-ctx.Done()
		time.Sleep(150 * time.Millisecond)
		finished.Store(true)
		return nil, ctx.Err()
	}})
	r.ask(1, 1, nil)
	<-started
	_ = r.node.Close()
	_ = r.wantEnd()
	if !finished.Load() {
		t.Fatal("the gate returned while an operation still ran")
	}
}

func TestNoReplyIsWrittenForAnOperationThatEndedAfterTheLink(t *testing.T) {
	link, node := newUnitGateLink(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		link.perform(ctx, 1, func(context.Context, []byte) ([]byte, error) { return []byte("late"), nil }, nil)
		close(done)
	}()
	_ = node.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, _ := node.Read(make([]byte, 64)); n != 0 {
		t.Fatalf("%d bytes were written", n)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the operation's slot was not freed")
	}
}

func TestAHeldRecordLoadDoesNotSendARequestAfterTheLinkEnded(t *testing.T) {
	server := newRelayServer(t, nil)
	gate, release := make(chan struct{}), make(chan struct{})
	live := &liveRecord{rec: pairedAt(server.URL), state: recordPaired}
	relay := productionGateRelay(func() (gateRecord, recordState) {
		close(gate)
		<-release
		return live.load()
	})
	pin := gatePin{account: testAccount, origin: server.URL}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := relay.operations(func() gatePin { return pin })[relayOpMCP](ctx, mustMCP(t, "", goodMessage))
		done <- err
	}()
	<-gate
	cancel()
	close(release)
	if err := <-done; err == nil || server.count() != 0 {
		t.Fatalf("got %v and %d requests", err, server.count())
	}
}

func TestTheProductionClientsRefuseADestinationThePolicyDeniesAndReachLoopbackOverHTTP(t *testing.T) {
	server := newRelayServer(t, nil)
	load := func(server string) func() (gateRecord, recordState) {
		return func() (gateRecord, recordState) { return pairedAt(server), recordPaired }
	}
	for name, target := range map[string]string{"a private address": "https://10.255.255.1", "a link-local address": "https://169.254.169.254"} {
		t.Run(name, func(t *testing.T) {
			relay := productionGateRelay(load(target))
			relay.post = 3 * time.Second
			pin := gatePin{account: testAccount, origin: target}
			started := time.Now()
			if _, err := relay.operations(func() gatePin { return pin })[relayOpMCP](t.Context(), mustMCP(t, "", goodMessage)); err == nil || time.Since(started) > 2*time.Second {
				t.Fatalf("got %v after %v", err, time.Since(started))
			}
		})
	}
	relay := productionGateRelay(load(server.URL))
	pin := gatePin{account: testAccount, origin: server.URL}
	out, err := relay.operations(func() gatePin { return pin })[relayOpMCP](t.Context(), mustMCP(t, "", goodMessage))
	if err != nil || !bytes.Equal(out, encodeRelayReply(200, []byte(`{"ok":true}`))) {
		t.Fatalf("got %q %v", out, err)
	}
}
