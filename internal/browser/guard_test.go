package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCommand struct {
	ID      int64
	Session string
	Method  string
	Params  json.RawMessage
	Raw     []byte
}

type fakeChrome struct {
	t      *testing.T
	out    *io.PipeWriter
	handle func(fakeCommand) (any, *cdpError)
	mu     sync.Mutex
	cmds   []fakeCommand
	wmu    sync.Mutex
	closed chan struct{}
}

func newFakeChrome(t *testing.T, handle func(fakeCommand) (any, *cdpError)) (*fakeChrome, io.WriteCloser, io.Reader) {
	t.Helper()
	cmdR, cmdW := io.Pipe()
	outR, outW := io.Pipe()
	fc := &fakeChrome{t: t, out: outW, handle: handle, closed: make(chan struct{})}
	go func() {
		defer close(fc.closed)
		defer outW.Close()
		br := bufio.NewReader(cmdR)
		for {
			msg, err := readMessage(br)
			if err != nil {
				return
			}
			var m struct {
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(msg, &m) != nil {
				return
			}
			cmd := fakeCommand{ID: m.ID, Session: m.SessionID, Method: m.Method, Params: m.Params, Raw: msg}
			fc.mu.Lock()
			fc.cmds = append(fc.cmds, cmd)
			fc.mu.Unlock()
			go fc.answer(cmd)
		}
	}()
	t.Cleanup(func() { _ = cmdW.Close(); _ = outR.Close() })
	return fc, cmdW, outR
}

func (fc *fakeChrome) answer(cmd fakeCommand) {
	var res any = map[string]any{}
	var cerr *cdpError
	if fc.handle != nil {
		res, cerr = fc.handle(cmd)
	}
	if res == nil {
		res = map[string]any{}
	}
	reply := map[string]any{"id": cmd.ID}
	if cerr != nil {
		reply["error"] = cerr
	} else {
		reply["result"] = res
	}
	fc.send(reply)
}

func (fc *fakeChrome) send(v any) {
	b, _ := json.Marshal(v)
	fc.wmu.Lock()
	defer fc.wmu.Unlock()
	_, _ = fc.out.Write(append(b, 0))
}

func (fc *fakeChrome) emit(session, method string, params any) {
	ev := map[string]any{"method": method, "params": params}
	if session != "" {
		ev["sessionId"] = session
	}
	fc.send(ev)
}

func (fc *fakeChrome) attach(session, target, kind string, waiting bool) {
	fc.emit("", "Target.attachedToTarget", map[string]any{
		"sessionId": session, "waitingForDebugger": waiting,
		"targetInfo": map[string]any{"targetId": target, "type": kind},
	})
}

func (fc *fakeChrome) commands(method string) []fakeCommand {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	var out []fakeCommand
	for _, c := range fc.cmds {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (fc *fakeChrome) order(session string) []string {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	var out []string
	for _, c := range fc.cmds {
		if c.Session == session {
			out = append(out, c.Method)
		}
	}
	return out
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newGuarded(t *testing.T, handle func(fakeCommand) (any, *cdpError)) (*Guard, *fakeChrome, *Filter, *cdp) {
	t.Helper()
	f := startTestFilter(t, FilterConfig{})
	g := NewGuard(f)
	fc, w, r := newFakeChrome(t, handle)
	c := g.Connect(w, r)
	return g, fc, f, c
}

func challengeEvent(fc *fakeChrome, session, request, source, origin, scheme string) {
	fc.emit(session, "Fetch.authRequired", map[string]any{
		"requestId":     request,
		"authChallenge": map[string]any{"source": source, "origin": origin, "scheme": scheme, "realm": "r"},
	})
}

func responseTo(fc *fakeChrome, session, request string) (string, []byte, bool) {
	for _, c := range fc.commands("Fetch.continueWithAuth") {
		var p struct {
			RequestID string `json:"requestId"`
			Response  struct {
				Response string `json:"response"`
			} `json:"authChallengeResponse"`
		}
		_ = json.Unmarshal(c.Params, &p)
		if c.Session == session && p.RequestID == request {
			return p.Response.Response, c.Raw, true
		}
	}
	return "", nil, false
}

func TestGuardAnswersOnlyTheFiltersOwnChallenge(t *testing.T) {
	g, fc, f, _ := newGuarded(t, nil)
	own := "http://" + f.Addr()
	tests := []struct {
		name, source, origin, scheme string
		want                         string
	}{
		{"the filter", "Proxy", own, "basic", "ProvideCredentials"},
		{"the filter, scheme in capitals", "Proxy", own, "Basic", "ProvideCredentials"},
		{"an origin at the filter's address", "Server", own, "basic", "CancelAuth"},
		{"an origin", "Server", "https://example.test", "basic", "CancelAuth"},
		{"another port on the same host", "Proxy", "http://127.0.0.1:1", "basic", "CancelAuth"},
		{"another host", "Proxy", "http://127.0.0.2:" + strings.Split(f.Addr(), ":")[1], "basic", "CancelAuth"},
		{"the filter over https", "Proxy", "https://" + f.Addr(), "basic", "CancelAuth"},
		{"another scheme of authentication", "Proxy", own, "digest", "CancelAuth"},
		{"no source", "", own, "basic", "CancelAuth"},
	}
	for i, tt := range tests {
		request := fmt.Sprintf("r%d", i)
		challengeEvent(fc, "s1", request, tt.source, tt.origin, tt.scheme)
		eventually(t, tt.name, func() bool { _, _, ok := responseTo(fc, "s1", request); return ok })
		got, raw, _ := responseTo(fc, "s1", request)
		if got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
		if has := bytes.Contains(raw, []byte(f.secret)); has != (tt.want == "ProvideCredentials") {
			t.Errorf("%s: the secret was sent: %v", tt.name, has)
		}
	}
	for _, c := range fc.commands("Fetch.continueWithAuth") {
		if bytes.Contains(c.Raw, []byte(f.secret)) && !bytes.Contains(c.Raw, []byte("ProvideCredentials")) {
			t.Errorf("the secret is in a command that is not an answer: %s", c.Raw)
		}
	}
	if g.answers.Load() != 2 {
		t.Errorf("%d answers", g.answers.Load())
	}
}

func TestGuardAnswersEachRequestOnce(t *testing.T) {
	_, fc, f, _ := newGuarded(t, nil)
	own := "http://" + f.Addr()
	challengeEvent(fc, "s1", "same", "Proxy", own, "basic")
	eventually(t, "the first answer", func() bool { return len(fc.commands("Fetch.continueWithAuth")) == 1 })
	challengeEvent(fc, "s1", "same", "Proxy", own, "basic")
	eventually(t, "the second answer", func() bool { return len(fc.commands("Fetch.continueWithAuth")) == 2 })
	challengeEvent(fc, "s2", "same", "Proxy", own, "basic")
	eventually(t, "the third answer", func() bool { return len(fc.commands("Fetch.continueWithAuth")) == 3 })
	cmds := fc.commands("Fetch.continueWithAuth")
	var answers []string
	for _, c := range cmds {
		var p struct {
			Response struct {
				Response string `json:"response"`
			} `json:"authChallengeResponse"`
		}
		_ = json.Unmarshal(c.Params, &p)
		answers = append(answers, c.Session+":"+p.Response.Response)
	}
	slices.Sort(answers)
	want := []string{"s1:CancelAuth", "s1:ProvideCredentials", "s2:ProvideCredentials"}
	if !slices.Equal(answers, want) {
		t.Fatalf("%v, want %v", answers, want)
	}
}

func TestGuardAnswersOnceEvenAfterManyOtherRequests(t *testing.T) {
	g, _, _, _ := newGuarded(t, nil)
	if !g.firstAnswer("s1", "first") {
		t.Fatal("the first challenge was refused")
	}
	for i := 1; i < guardAnswerKeep; i++ {
		if !g.firstAnswer("s1", fmt.Sprintf("other-%d", i)) {
			t.Fatalf("challenge %d was refused", i)
		}
	}
	if g.firstAnswer("s1", "first") {
		t.Fatal("a request that was answered was answered again after the bookkeeping filled")
	}
	if g.firstAnswer("s1", "one-more") {
		t.Fatal("a challenge was answered with the bookkeeping full")
	}
	g.detached(cdpEvent{Method: "Target.detachedFromTarget", Params: json.RawMessage(`{"sessionId":"s1"}`)})
	if !g.firstAnswer("s2", "after-detach") {
		t.Fatal("the room of a session that went away was not given back")
	}
}

func TestGuardKeepsTheBacklogReasonWhenAWriteFailsFirst(t *testing.T) {
	g, _, _, c := newGuarded(t, nil)
	c.mu.Lock()
	c.cause = errEventBacklog
	c.mu.Unlock()
	_ = g.fail(errors.New("devtools: writing to the browser: io: read/write on closed pipe"))
	if !errors.Is(g.Err(), errEventBacklog) {
		t.Fatalf("the guard's error: %v", g.Err())
	}
}

func TestGuardClosesWhenAContinuationFails(t *testing.T) {
	for _, method := range []string{"Fetch.continueRequest", "Fetch.continueWithAuth"} {
		t.Run(method, func(t *testing.T) {
			g, fc, f, _ := newGuarded(t, func(c fakeCommand) (any, *cdpError) {
				if c.Method == method {
					return nil, &cdpError{Code: -32000, Message: "invalid state"}
				}
				return nil, nil
			})
			if method == "Fetch.continueRequest" {
				fc.emit("s1", "Fetch.requestPaused", map[string]any{"requestId": "r1"})
			} else {
				challengeEvent(fc, "s1", "r1", "Proxy", "http://"+f.Addr(), "basic")
			}
			select {
			case <-fc.closed:
			case <-time.After(5 * time.Second):
				t.Fatal("the pipe to the browser stayed open after a continuation failed")
			}
			if g.Err() == nil {
				t.Fatal("no error recorded")
			}
			if g.Pending() == 0 && method == "Fetch.continueRequest" {
				t.Fatal("a request that was not continued counts as released")
			}
			if conn, err := net.DialTimeout("tcp", f.Addr(), time.Second); err == nil {
				_ = conn.Close()
				t.Fatal("the filter still listens after a continuation failed")
			}
		})
	}
}

func TestGuardResumesATargetOnlyAfterFetchIsEnabled(t *testing.T) {
	release := make(chan struct{})
	_, fc, _, _ := newGuarded(t, func(c fakeCommand) (any, *cdpError) {
		if c.Method == "Fetch.enable" && c.Session == "slow" {
			<-release
		}
		return nil, nil
	})
	fc.attach("slow", "T1", "page", true)
	eventually(t, "Fetch.enable on the slow target", func() bool { return len(fc.order("slow")) >= 1 })
	time.Sleep(100 * time.Millisecond)
	if got := fc.order("slow"); !slices.Equal(got, []string{"Fetch.enable"}) {
		t.Fatalf("before Fetch.enable answered: %v", got)
	}
	close(release)
	eventually(t, "the resume", func() bool { return len(fc.order("slow")) == 3 })
	if got := fc.order("slow"); !slices.Equal(got, []string{"Fetch.enable", "Target.setAutoAttach", "Runtime.runIfWaitingForDebugger"}) {
		t.Fatalf("order: %v", got)
	}

	fc.attach("child", "T2", "iframe", true)
	fc.attach("settled", "T3", "page", false)
	eventually(t, "the nested and the settled target", func() bool { return len(fc.order("child")) == 3 && len(fc.order("settled")) == 2 })
	if got := fc.order("settled"); slices.Contains(got, "Runtime.runIfWaitingForDebugger") {
		t.Fatalf("a target that was not waiting was resumed: %v", got)
	}
	for _, c := range fc.commands("Fetch.enable") {
		var p struct {
			Handle   bool             `json:"handleAuthRequests"`
			Patterns []map[string]any `json:"patterns"`
		}
		_ = json.Unmarshal(c.Params, &p)
		if !p.Handle || len(p.Patterns) != 1 || p.Patterns[0]["urlPattern"] != "*" || p.Patterns[0]["requestStage"] != "Request" {
			t.Errorf("Fetch.enable params: %s", c.Params)
		}
	}
	for _, c := range fc.commands("Target.setAutoAttach") {
		var p map[string]any
		_ = json.Unmarshal(c.Params, &p)
		if p["autoAttach"] != true || p["waitForDebuggerOnStart"] != true || p["flatten"] != true {
			t.Errorf("setAutoAttach params: %s", c.Params)
		}
	}
}

func TestGuardFailureClosesTheBrowserAndTheTunnels(t *testing.T) {
	echo := newEchoTarget(t)
	f := startTestFilter(t, FilterConfig{AllowLAN: true, ports: []int{echo.port()}})
	g := NewGuard(f)
	fc, w, r := newFakeChrome(t, func(c fakeCommand) (any, *cdpError) {
		if c.Method == "Fetch.enable" {
			return nil, &cdpError{Code: -32000, Message: "not today"}
		}
		return nil, nil
	})
	_ = g.Connect(w, r)
	tunnel := sendToFilter(t, f, connectRequest(echo.addr(), f.credentials()))
	if tunnel.status != http.StatusOK {
		t.Fatalf("tunnel %d", tunnel.status)
	}

	fc.attach("s1", "T1", "page", true)
	select {
	case <-fc.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe to the browser stayed open after a failed setup")
	}
	if g.Err() == nil {
		t.Fatal("no error recorded")
	}
	if got := fc.order("s1"); slices.Contains(got, "Runtime.runIfWaitingForDebugger") {
		t.Fatalf("the target was resumed without Fetch: %v", got)
	}
	_ = tunnel.conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := tunnel.br.ReadByte(); !errors.Is(err, io.EOF) && !isReset(err) {
		t.Fatalf("an open tunnel survived the failed setup: %v", err)
	}
	eventually(t, "the filter to stop listening", func() bool {
		conn, err := net.DialTimeout("tcp", f.Addr(), 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	})
}

func TestGuardToleratesWorkersWithoutFetch(t *testing.T) {
	g, fc, _, _ := newGuarded(t, func(c fakeCommand) (any, *cdpError) {
		if c.Method == "Fetch.enable" && (c.Session == "w1" || c.Session == "p1") {
			return nil, &cdpError{Code: -32601, Message: "'Fetch.enable' wasn't found"}
		}
		return nil, nil
	})
	fc.attach("w1", "W1", "worker", true)
	eventually(t, "the worker's resume", func() bool { return len(fc.order("w1")) == 3 })
	if g.Err() != nil {
		t.Fatalf("a worker without the Fetch domain failed the setup: %v", g.Err())
	}
	fc.attach("p1", "P1", "page", true)
	select {
	case <-fc.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("a page without Fetch did not close the browser")
	}
	if got := fc.order("p1"); slices.Contains(got, "Runtime.runIfWaitingForDebugger") {
		t.Fatalf("a page without Fetch was resumed: %v", got)
	}
}

func TestGuardToleratesOnlyAMissingFetchOnAWorker(t *testing.T) {
	for _, method := range []string{"Target.setAutoAttach", "Runtime.runIfWaitingForDebugger"} {
		t.Run(method, func(t *testing.T) {
			g, fc, _, _ := newGuarded(t, func(c fakeCommand) (any, *cdpError) {
				if c.Method == method && c.Session == "w1" {
					return nil, &cdpError{Code: -32601, Message: "'" + method + "' wasn't found"}
				}
				return nil, nil
			})
			fc.attach("w1", "W1", "worker", true)
			select {
			case <-fc.closed:
			case <-time.After(5 * time.Second):
				t.Fatal("a worker that could not be guarded did not close the browser")
			}
			if g.Err() == nil {
				t.Fatal("no error recorded")
			}
		})
	}
}

func TestGuardContinuesEveryPausedRequest(t *testing.T) {
	g, fc, _, _ := newGuarded(t, func(c fakeCommand) (any, *cdpError) {
		if c.Method == "Fetch.continueRequest" {
			time.Sleep(time.Millisecond)
		}
		return nil, nil
	})
	const waves, perWave = 6, 400
	for wave := range waves {
		for i := range perWave {
			fc.emit(fmt.Sprintf("s%d", i%5), "Fetch.requestPaused", map[string]any{"requestId": fmt.Sprintf("w%d-%d", wave, i)})
		}
		eventually(t, "the wave to be released", func() bool { return len(fc.commands("Fetch.continueRequest")) == (wave+1)*perWave })
	}
	eventually(t, "nothing pending", func() bool { return g.Pending() == 0 })
	seen := map[string]bool{}
	for _, c := range fc.commands("Fetch.continueRequest") {
		var p struct {
			RequestID string `json:"requestId"`
		}
		_ = json.Unmarshal(c.Params, &p)
		seen[p.RequestID] = true
	}
	if len(seen) != waves*perWave || g.paused.Load() != waves*perWave {
		t.Fatalf("%d requests continued, %d paused", len(seen), g.paused.Load())
	}
}

func TestGuardToleratesATargetThatIsGone(t *testing.T) {
	gone := func(c fakeCommand) (any, *cdpError) {
		if c.Method == "Fetch.enable" || c.Method == "Fetch.continueRequest" {
			return nil, &cdpError{Code: codeNoSession, Message: "Session with given id not found."}
		}
		return nil, nil
	}
	g, fc, _, _ := newGuarded(t, gone)
	fc.emit("gone", "Fetch.requestPaused", map[string]any{"requestId": "x"})
	eventually(t, "the release", func() bool { return g.paused.Load() == 1 && g.Pending() == 0 })
	fc.attach("vanished", "T9", "page", true)
	eventually(t, "the attach to be tried", func() bool { return len(fc.order("vanished")) >= 1 })
	time.Sleep(100 * time.Millisecond)
	if g.Err() != nil {
		t.Fatalf("a target that vanished while it was set up failed the guard: %v", g.Err())
	}
	select {
	case <-fc.closed:
		t.Fatal("the pipe to the browser was closed for a target that vanished")
	default:
	}
}

func TestEventBacklogClosesTheBrowser(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	g, fc, f, c := newGuarded(t, func(cmd fakeCommand) (any, *cdpError) {
		if cmd.Method == "Fetch.continueRequest" {
			<-block
		}
		return nil, nil
	})
	for i := range eventQueue + eventWorkers + 64 {
		fc.emit("s", "Fetch.requestPaused", map[string]any{"requestId": fmt.Sprint(i)})
	}
	select {
	case <-fc.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("a backlog of events did not close the pipe to the browser")
	}
	eventually(t, "the filter to close", func() bool {
		conn, err := net.DialTimeout("tcp", f.Addr(), 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	})
	if !errors.Is(g.Err(), errEventBacklog) {
		t.Fatalf("the guard's error: %v", g.Err())
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the connection did not end")
	}
	if err := c.Call(context.Background(), "", "Browser.getVersion", nil, nil); !errors.Is(err, errEventBacklog) {
		t.Fatalf("a call after the overflow: %v", err)
	}
}

func TestEventsDoNotBlockReplies(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	_, fc, _, c := newGuarded(t, func(cmd fakeCommand) (any, *cdpError) {
		if cmd.Method == "Fetch.continueRequest" {
			<-block
		}
		return map[string]any{"product": "fake"}, nil
	})
	for i := range 200 {
		fc.emit("s", "Fetch.requestPaused", map[string]any{"requestId": fmt.Sprint(i)})
	}
	eventually(t, "the workers to be busy", func() bool { return len(fc.commands("Fetch.continueRequest")) >= eventWorkers })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var out struct {
		Product string `json:"product"`
	}
	if err := c.Call(ctx, "", "Browser.getVersion", nil, &out); err != nil || out.Product != "fake" {
		t.Fatalf("a reply behind a pile of events: %q %v", out.Product, err)
	}
}

type navigateFunc func(c fakeCommand, fc *fakeChrome, origin string) (any, *cdpError)

func installWith(t *testing.T, navigate navigateFunc) (*Guard, *fakeChrome, error) {
	t.Helper()
	f := startTestFilter(t, FilterConfig{})
	g := NewGuard(f)
	origin := "http://" + f.Addr()
	var fc *fakeChrome
	var w io.WriteCloser
	var r io.Reader
	fc, w, r = newFakeChrome(t, func(c fakeCommand) (any, *cdpError) {
		switch c.Method {
		case "Target.createTarget":
			go fc.attach("warm", "WARM", "page", true)
			return map[string]any{"targetId": "WARM"}, nil
		case "Page.navigate":
			return navigate(c, fc, origin)
		}
		return nil, nil
	})
	g.Connect(w, r)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return g, fc, g.Install(ctx)
}

func TestGuardWarmUpAnswersTheChallengeAndClosesItsTab(t *testing.T) {
	g, fc, err := installWith(t, func(c fakeCommand, fc *fakeChrome, origin string) (any, *cdpError) {
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(c.Params, &p)
		if c.Session != "warm" || p.URL != origin+"/" {
			return nil, &cdpError{Code: -32000, Message: "unexpected navigation " + p.URL}
		}
		challengeEvent(fc, "warm", "warm-1", "Proxy", origin, "basic")
		eventually(t, "the answer", func() bool { return len(fc.commands("Fetch.continueWithAuth")) == 1 })
		return map[string]any{"frameId": "F"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := fc.commands("Target.setAutoAttach"); len(got) == 0 || got[0].Session != "" {
		t.Fatalf("auto-attach was not set on the browser first: %v", got)
	}
	if len(fc.commands("Target.closeTarget")) != 1 || g.answers.Load() != 1 {
		t.Fatalf("closeTarget %d, answers %d", len(fc.commands("Target.closeTarget")), g.answers.Load())
	}
	var created struct {
		Background bool `json:"background"`
	}
	_ = json.Unmarshal(fc.commands("Target.createTarget")[0].Params, &created)
	if !created.Background {
		t.Error("the warm-up tab was not opened in the background")
	}
}

func TestGuardWarmUpFailureFailsTheStart(t *testing.T) {
	tests := map[string]navigateFunc{
		"the navigation fails": func(fakeCommand, *fakeChrome, string) (any, *cdpError) {
			return map[string]any{"errorText": "net::ERR_TUNNEL_CONNECTION_FAILED"}, nil
		},
		"the navigation fails after the challenge was answered": func(_ fakeCommand, fc *fakeChrome, origin string) (any, *cdpError) {
			challengeEvent(fc, "warm", "warm-1", "Proxy", origin, "basic")
			eventually(t, "the answer", func() bool { return len(fc.commands("Fetch.continueWithAuth")) == 1 })
			return map[string]any{"errorText": "net::ERR_ABORTED"}, nil
		},
		"nobody asks for the credentials": func(fakeCommand, *fakeChrome, string) (any, *cdpError) {
			return map[string]any{"frameId": "F"}, nil
		},
		"the browser refuses to navigate": func(fakeCommand, *fakeChrome, string) (any, *cdpError) {
			return nil, &cdpError{Code: -32000, Message: "no"}
		},
	}
	for name, navigate := range tests {
		t.Run(name, func(t *testing.T) {
			g, fc, err := installWith(t, navigate)
			if err == nil || g.Err() == nil {
				t.Fatal("the start went ahead")
			}
			select {
			case <-fc.closed:
			case <-time.After(5 * time.Second):
				t.Fatal("the pipe to the browser stayed open")
			}
			if conn, derr := net.DialTimeout("tcp", g.filter.Addr(), time.Second); derr == nil {
				_ = conn.Close()
				t.Fatal("the filter still listens")
			}
		})
	}
}

func TestGuardDoesNotAnswerForASessionThatWentAway(t *testing.T) {
	g, _, _, _ := newGuarded(t, nil)
	g.detached(cdpEvent{Method: "Target.detachedFromTarget", Params: json.RawMessage(`{"sessionId":"gone"}`)})
	if g.firstAnswer("gone", "late") {
		t.Fatal("a challenge of a session that had detached was answered")
	}
	if g.nAnswers != 0 {
		t.Fatalf("a session that went away holds %d answers", g.nAnswers)
	}
	if !g.firstAnswer("alive", "r") {
		t.Fatal("a live session was refused")
	}
}

type slowStart struct {
	guard  *Guard
	chrome *fakeChrome
}

func newSlowStart(t *testing.T, stepWait time.Duration, before func(fakeCommand)) slowStart {
	t.Helper()
	f := startTestFilter(t, FilterConfig{})
	g := NewGuard(f)
	g.stepWait = stepWait
	continued := make(chan struct{})
	var fc *fakeChrome
	var w io.WriteCloser
	var r io.Reader
	fc, w, r = newFakeChrome(t, func(c fakeCommand) (any, *cdpError) {
		before(c)
		switch c.Method {
		case "Target.createTarget":
			go fc.attach("warm", "WARM", "page", true)
			return map[string]any{"targetId": "WARM"}, nil
		case "Page.navigate":
			challengeEvent(fc, "warm", "warm-1", "Proxy", g.origin, "basic")
			select {
			case <-continued:
			case <-time.After(5 * time.Second):
			}
		case "Fetch.continueWithAuth":
			close(continued)
		}
		return nil, nil
	})
	g.Connect(w, r)
	return slowStart{guard: g, chrome: fc}
}

func (s slowStart) closed(t *testing.T) {
	t.Helper()
	select {
	case <-s.chrome.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe to the browser stayed open")
	}
	if accepting(s.guard.filter.Addr()) {
		t.Fatal("the filter still listens")
	}
}

func accepting(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func TestGuardWaitsForABrowserThatAnswersLateWhileItStarts(t *testing.T) {
	const stepWait, late = 50 * time.Millisecond, 400 * time.Millisecond
	for _, method := range []string{"Fetch.enable", "Target.setAutoAttach", "Runtime.runIfWaitingForDebugger", "Fetch.continueWithAuth"} {
		t.Run(method, func(t *testing.T) {
			s := newSlowStart(t, stepWait, func(c fakeCommand) {
				if c.Session == "warm" && c.Method == method {
					time.Sleep(late)
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.guard.Install(ctx); err != nil {
				t.Fatalf("a start with time left was given up on: %v", err)
			}
			want := []string{"Fetch.enable", "Target.setAutoAttach", "Runtime.runIfWaitingForDebugger", "Page.navigate"}
			if got := s.chrome.order("warm"); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Fatalf("order: %v", got)
			}
		})
	}
}

func TestGuardEndsAStartThatIsNeverAnsweredWithTheStart(t *testing.T) {
	const stepWait, budget = 50 * time.Millisecond, 600 * time.Millisecond
	steps := []string{"Fetch.enable", "Target.setAutoAttach", "Runtime.runIfWaitingForDebugger"}
	for i, method := range steps {
		t.Run(method, func(t *testing.T) {
			never := make(chan struct{})
			t.Cleanup(func() { close(never) })
			s := newSlowStart(t, stepWait, func(c fakeCommand) {
				if c.Session == "warm" && c.Method == method {
					<-never
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), budget)
			defer cancel()
			begun := time.Now()
			err := s.guard.Install(ctx)
			took := time.Since(begun)
			if !errors.Is(err, context.DeadlineExceeded) || s.guard.Err() == nil {
				t.Fatalf("a start nobody answered: %v", err)
			}
			if ctx.Err() == nil {
				t.Fatalf("it ended after %s, before the start did", took)
			}
			if took > budget+5*time.Second {
				t.Fatalf("it ended after %s, long after the start's %s", took, budget)
			}
			s.closed(t)
			if got := s.chrome.order("warm"); !slices.Equal(got, steps[:i+1]) {
				t.Fatalf("after %s got no answer: %v", method, got)
			}
		})
	}
}

func TestGuardGivesATabLeftFromTheStartOnlyOneMoreStep(t *testing.T) {
	const stepWait, late = 500 * time.Millisecond, time.Second
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	var s slowStart
	s = newSlowStart(t, stepWait, func(c fakeCommand) {
		switch {
		case c.Session == "restored" && c.Method == "Fetch.enable":
			<-never
		case c.Method == "Target.createTarget":
			s.chrome.attach("restored", "RESTORED", "page", true)
		case c.Session == "warm" && c.Method == "Runtime.runIfWaitingForDebugger":
			time.Sleep(late)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.guard.Install(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := s.guard.Err(); err != nil {
		t.Fatalf("the end of a start that went well failed the guard: %v", err)
	}
	eventually(t, "the guard to give up on the tab", func() bool { return s.guard.Err() != nil })
	if err := s.guard.Err(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the guard's error: %v", err)
	}
	s.closed(t)
	if got := s.chrome.order("restored"); !slices.Equal(got, []string{"Fetch.enable"}) {
		t.Fatalf("a tab that was never guarded: %v", got)
	}
}

func TestGuardBoundsAStepAfterTheStart(t *testing.T) {
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	s := newSlowStart(t, 300*time.Millisecond, func(c fakeCommand) {
		if c.Session == "later" {
			<-never
		}
	})
	if err := s.guard.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.chrome.attach("later", "LATER", "page", true)
	eventually(t, "the guard to give up on the tab", func() bool { return s.guard.Err() != nil })
	s.closed(t)
	if got := s.chrome.order("later"); !slices.Equal(got, []string{"Fetch.enable"}) {
		t.Fatalf("a tab that was never guarded: %v", got)
	}
}
