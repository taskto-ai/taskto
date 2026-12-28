package nodemodels

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
)

func TestAReplyIsStreamedAsItComes(t *testing.T) {
	f, r := ollamaRig(t)
	next := make(chan struct{})
	f.chats(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Set-Cookie", "a=b")
		w.Header().Set("X-Program", "x")
		_, _ = io.WriteString(w, ": thinking\n\nevent: x\n"+word("one")+"\n\n")
		_ = http.NewResponseController(w).Flush()
		<-next
		_, _ = io.WriteString(w, word("two")+"\r\n\r\ndata:[DONE]\n\n")
	})
	res, err := r.open(t.Context(), "POST", "/models/users/7/chat", hello, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("Set-Cookie") != "" || res.Header.Get("X-Program") != "" {
		t.Errorf("headers %v", res.Header)
	}
	lines := bufio.NewReader(res.Body)
	first, err := lines.ReadString('\n')
	if err != nil || first != word("one")+"\n" {
		t.Fatalf("%q %v before the program said more", first, err)
	}
	close(next)
	rest, err := io.ReadAll(lines)
	if err != nil || string(rest) != "\n"+word("two")+"\n\ndata: [DONE]\n\n" {
		t.Fatalf("%q %v", rest, err)
	}
}

func TestAnotherPersonOrServerIsRefused(t *testing.T) {
	f, r := ollamaRig(t)
	for _, method := range []string{"GET", "POST"} {
		path := map[string]string{"GET": "", "POST": "/chat"}[method]
		for _, user := range []string{"8", "07", "7%20", "-7", "x"} {
			r.refuses("user "+user, r.do(method, "/models/users/"+user+path, hello), 400, "invalid")
		}
		for name, sent := range map[string][]string{"another": {strings.Repeat("f", 32)}, "none": nil, "empty": {""}, "two": {testIdentity, testIdentity}} {
			r.refuses(name+" identity", r.with(method, "/models/users/7"+path, hello, http.Header{IdentityHeader: sent}), 400, "invalid")
		}
		r.refuses("query", r.do(method, "/models/users/7"+path+"?address=192.0.2.1:80", hello), 400, "invalid")
	}
	if calls := f.saw(); len(calls) != 0 {
		t.Fatalf("the program was asked %v", calls)
	}
}

func TestOffPausedAndUnsafeRefuseBeforeTheProgramIsAsked(t *testing.T) {
	for name, tc := range map[string]struct {
		set    func(*rig)
		status int
		code   string
	}{
		"off":        {func(r *rig) { r.off = true }, 403, "model_off"},
		"unreadable": {func(r *rig) { r.broken = errors.New("damaged") }, 403, "model_off"},
		"paused":     {func(r *rig) { r.hold = nodeactivity.Paused }, 409, "paused"},
		"unsafe":     {func(r *rig) { r.hold = nodeactivity.UnsafeAccount }, 409, "unsafe_account"},
	} {
		f, r := ollamaRig(t)
		r.change(func() { tc.set(r) })
		r.refuses(name+" list", r.list(), tc.status, tc.code)
		r.refuses(name+" chat", r.chat(hello), tc.status, tc.code)
		if calls := f.saw(); len(calls) != 0 {
			t.Errorf("%s: the program was asked %v", name, calls)
		}
	}
}

func (r *rig) running(f *fakeProgram) (body *bufio.Reader, cancel context.CancelFunc) {
	r.t.Helper()
	f.chats(f.hanging(word("one") + "\n\n"))
	ctx, cancel := context.WithTimeout(r.t.Context(), soon)
	r.t.Cleanup(cancel)
	res, err := r.open(ctx, "POST", "/models/users/7/chat", hello, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = res.Body.Close() })
	body = bufio.NewReader(res.Body)
	if line, err := body.ReadString('\n'); err != nil || line != word("one")+"\n" {
		r.t.Fatalf("%d %q %v", res.StatusCode, line, err)
	}
	return body, cancel
}

func (r *rig) isCut(f *fakeProgram, body io.Reader) {
	r.t.Helper()
	rest, err := io.ReadAll(body)
	if errors.Is(err, context.DeadlineExceeded) {
		r.t.Fatal("the reply was not cut in time")
	}
	if err == nil || strings.Contains(string(rest), "[DONE]") {
		r.t.Fatalf("the cut reply ends as if it were complete: %q", rest)
	}
	r.programLeft(f)
}

func (r *rig) programLeft(f *fakeProgram) {
	r.t.Helper()
	select {
	case <-f.ended:
	case <-time.After(5 * time.Second):
		r.t.Fatal("the program's connection is still open")
	}
}

func TestCancelClosesTheProgramsConnection(t *testing.T) {
	f, r := ollamaRig(t)
	_, cancel := r.running(f)
	cancel()
	r.programLeft(f)
	within(t, "the call is gone", func() bool { return len(r.models.Activity()) == 0 })
}

func TestCancelBeforeTheFirstEventClosesTheProgramsConnection(t *testing.T) {
	f, r := ollamaRig(t)
	f.chats(f.hanging(""))
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		if res, err := r.open(ctx, "POST", "/models/users/7/chat", hello, nil); err == nil {
			_ = res.Body.Close()
		}
	}()
	within(t, "the program is asked", func() bool { return len(f.saw()) == 3 })
	cancel()
	r.programLeft(f)
}

func TestOffOrAnotherAddressEndsARunningReplyAndAPauseDoesNot(t *testing.T) {
	for name, change := range map[string]func(*rig){
		"off":     func(r *rig) { r.off = true },
		"address": func(r *rig) { r.declared.Address = Ollama.DefaultAddress() },
		"damaged": func(r *rig) { r.broken = errors.New("damaged") },
	} {
		t.Run(name, func(t *testing.T) {
			f, r := ollamaRig(t)
			body, _ := r.running(f)
			r.change(func() { r.hold = nodeactivity.Paused })
			select {
			case <-f.ended:
				t.Fatal("a pause ends the reply")
			case <-time.After(100 * time.Millisecond):
			}
			r.change(func() { change(r) })
			r.isCut(f, body)
		})
	}
}

func TestAReplyThatBreaksIsNeverComplete(t *testing.T) {
	f, r := ollamaRig(t)
	for name, tail := range map[string]string{
		"no end": "", "not JSON": "data: {\n\n", "a list": "data: []\n\n", "null": "data: null\n\n", "another line": "id: 1\n\n", "words": "sorry\n\n", "not text": "data: {\"a\":\"\xff\"}\n\n",
		"an error": `data: {"error":{"message":"out of memory"}}` + "\n\n",
	} {
		f.chats(say(200, "text/event-stream", word("one")+"\n\n"+tail))
		if g := r.chat(hello); g.err == nil || g.status != 200 || g.body != word("one")+"\n\n" {
			t.Errorf("%s: %+v", name, g)
		}
	}
	if !strings.Contains(r.log.String(), "out of memory") {
		t.Error("the program's words are not in the log")
	}
}

func TestAProgramThatRefusesGivesAClosedCodeAndNoneOfItsWords(t *testing.T) {
	f, r := ollamaRig(t)
	for name, tc := range map[string]struct {
		reply  http.HandlerFunc
		status int
		code   string
	}{
		"401":            {say(401, "text/plain", "secret words"), 502, "program_key"},
		"403":            {say(403, "text/plain", "secret words"), 502, "program_key"},
		"404":            {say(404, "text/plain", "secret words"), 404, "model_unknown"},
		"500":            {say(500, "text/plain", "secret words"), 502, "program_failed"},
		"201":            {say(201, "text/event-stream", "data: [DONE]\n\n"), 502, "program_failed"},
		"JSON":           {say(200, "application/json", `{"secret words":1}`), 502, "program_reply"},
		"no kind":        {say(200, "", "data: [DONE]\n\n"), 502, "program_reply"},
		"an error first": {stream(`data: {"error":"secret words"}`), 502, "program_failed"},
		"nothing":        {say(200, "text/event-stream", ""), 502, "program_reply"},
	} {
		f.chats(tc.reply)
		g := r.chat(hello)
		r.refuses(name, g, tc.status, tc.code)
		if strings.Contains(g.body, "secret words") {
			t.Errorf("%s: the program's words are in %q", name, g.body)
		}
	}
}

func limited(t *testing.T, change func(*Limits)) (*fakeProgram, *rig) {
	t.Helper()
	f := startFake(t)
	limits := quickLimits()
	change(&limits)
	return f, newRig(t, Declared{Program: Ollama, Address: f.address()}, limits)
}

func endless(event string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			if _, err := io.WriteString(w, event); err != nil {
				return
			}
		}
	}
}

func TestAReplyOverTheLimitsIsCut(t *testing.T) {
	f, r := limited(t, func(l *Limits) { l.Reply, l.Event = 64<<10, 4<<10 })
	f.chats(endless(word("more") + "\n\n"))
	if g := r.chat(hello); g.err == nil || len(g.body) > 80<<10 || strings.Contains(g.body, "[DONE]") {
		t.Errorf("an endless reply: %d bytes, %v", len(g.body), g.err)
	}
	f.chats(endless(": thinking\n\n"))
	r.refuses("endless comments", r.chat(hello), 502, "program_too_large")
	f.chats(endless("a"))
	r.refuses("an endless line", r.chat(hello), 502, "program_too_large")
	f.chats(stream(word(strings.Repeat("a", 5<<10)), "data: [DONE]"))
	r.refuses("an event over the limit", r.chat(hello), 502, "program_too_large")
	f.chats(stream(word(strings.Repeat("a", 3<<10)), "data: [DONE]"))
	if g := r.chat(hello); g.status != 200 || g.err != nil {
		t.Errorf("an event under the limit: %d %v", g.status, g.err)
	}
}

func TestEachTimeLimitEndsTheCall(t *testing.T) {
	const short = 80 * time.Millisecond
	t.Run("first", func(t *testing.T) {
		f, r := limited(t, func(l *Limits) { l.First = short })
		f.chats(f.hanging(": thinking\n\n"))
		r.refuses("no first event", r.chat(hello), 504, "program_timeout")
		r.programLeft(f)
	})
	t.Run("between", func(t *testing.T) {
		f, r := limited(t, func(l *Limits) { l.Between = short })
		body, _ := r.running(f)
		r.isCut(f, body)
	})
	t.Run("whole", func(t *testing.T) {
		f, r := limited(t, func(l *Limits) { l.Whole = 4 * short })
		f.chats(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			for req.Context().Err() == nil {
				_, _ = io.WriteString(w, word("more")+"\n\n")
				_ = http.NewResponseController(w).Flush()
				time.Sleep(5 * time.Millisecond)
			}
			f.ended <- struct{}{}
		})
		if g := r.chat(hello); g.err == nil || g.status != 200 {
			t.Errorf("%d %v", g.status, g.err)
		}
		r.programLeft(f)
	})
	t.Run("list", func(t *testing.T) {
		f, r := limited(t, func(l *Limits) { l.List = short })
		f.on("GET /api/tags", f.hanging(""))
		r.refuses("a slow list", r.list(), 504, "program_timeout")
		r.programLeft(f)
	})
}

func TestAThirdCallWaitsAndThenIsRefused(t *testing.T) {
	f, r := ollamaRig(t)
	_, first := r.running(f)
	r.running(f)
	r.refuses("a third call", r.chat(hello), 409, "model_busy")
	if n := len(r.models.Activity()); n != 2 {
		t.Fatalf("%d replies run", n)
	}
	first()
	r.programLeft(f)
	f.chats(stream("data: [DONE]"))
	if g := r.chat(hello); g.status != 200 || g.err != nil {
		t.Fatalf("after one ended: %+v", g)
	}
}

func TestOnlyAFewCallsWait(t *testing.T) {
	f, r := limited(t, func(l *Limits) { l.AtOnce, l.Waiting, l.Wait = 1, 1, time.Minute })
	_, cancel := r.running(f)
	waited := make(chan got, 1)
	go func() { waited <- r.chat(hello) }()
	within(t, "one call waits", func() bool {
		r.models.mu.Lock()
		defer r.models.mu.Unlock()
		return len(r.models.open) == 2
	})
	r.refuses("one more than waits", r.chat(hello), 409, "model_busy")
	r.change(func() { r.hold = nodeactivity.Paused })
	cancel()
	r.refuses("a call that waited while the computer was paused", <-waited, 409, "paused")
}

func TestAReplyHoldsAnUpdateAndIsActivity(t *testing.T) {
	f, r := ollamaRig(t)
	body, _ := r.running(f)
	if _, ok := r.models.Quiesce(); ok {
		t.Fatal("an update may start during a reply")
	}
	running := r.models.Activity()
	if len(running) != 1 || running[0].Kind != nodeactivity.Model || running[0].Name != "ollama" {
		t.Fatalf("%+v", running)
	}
	r.models.Close()
	r.isCut(f, body)
	r.refuses("after closing", r.chat(hello), 409, "closing")

	f, r = ollamaRig(t)
	release, ok := r.models.Quiesce()
	if !ok {
		t.Fatal("an idle node can't update")
	}
	r.refuses("while updating", r.chat(hello), 409, "closing")
	release()
	if g := r.chat(hello); g.status != 200 {
		t.Fatalf("after the update was given up: %+v", g)
	}
	onlyKnownPaths(t, f)
}

type fakeLink struct{ stopped, noGrant, done chan struct{} }

func (l fakeLink) Stopped() <-chan struct{}      { return l.stopped }
func (l fakeLink) WatchNoGrant() <-chan struct{} { return l.noGrant }
func (l fakeLink) Done() <-chan struct{}         { return l.done }

func TestALostGrantOrAStopEndsAReply(t *testing.T) {
	for name, end := range map[string]func(fakeLink){
		"stop":     func(l fakeLink) { close(l.stopped) },
		"no grant": func(l fakeLink) { l.noGrant <- struct{}{} },
	} {
		t.Run(name, func(t *testing.T) {
			f, r := ollamaRig(t)
			link := fakeLink{make(chan struct{}), make(chan struct{}), make(chan struct{})}
			r.models.Watch(link)
			body, _ := r.running(f)
			end(link)
			r.isCut(f, body)
		})
	}
}

func TestModelsNeedAnAccountAndADeclaration(t *testing.T) {
	declared := func() (Declared, bool, error) { return Declared{}, false, nil }
	if _, err := New(Config{Declared: declared}); err == nil {
		t.Error("no account is accepted")
	}
	if _, err := New(Config{Account: cliowner.Account{User: 7, Identity: testIdentity}}); err == nil {
		t.Error("no declaration is accepted")
	}
	m, err := New(Config{Account: cliowner.Account{User: 7, Identity: testIdentity}, Declared: declared})
	if err != nil || m.cfg.Limits != DefaultLimits {
		t.Errorf("%v", err)
	}
}
