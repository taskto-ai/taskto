package deskterm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type fakeShell struct {
	mu     sync.Mutex
	out    []byte
	grown  chan struct{}
	done   chan struct{}
	reason Reason
	typed  strings.Builder
	sizes  []Size
	reads  atomic.Int32
	closes []Reason
	hold   chan struct{}
	slow   time.Duration
}

func newShell(out string) *fakeShell {
	return &fakeShell{out: []byte(out), grown: make(chan struct{}), done: make(chan struct{})}
}

func (s *fakeShell) Done() <-chan struct{} { return s.done }

func (s *fakeShell) Reason() Reason {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reason
}

func (s *fakeShell) finish(last string, reason Reason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.out = append(s.out, last...)
	s.reason = reason
	if s.slow == 0 {
		close(s.done)
	} else {
		time.AfterFunc(s.slow, func() { close(s.done) })
	}
	close(s.grown)
	s.grown = make(chan struct{})
}

func (s *fakeShell) Read(ctx context.Context, after int64) (int64, []byte, error) {
	s.reads.Add(1)
	for {
		s.mu.Lock()
		grown, out, over := s.grown, s.out, s.reason != ""
		s.mu.Unlock()
		if after > int64(len(out)) {
			return 0, nil, ErrCursor
		}
		if int(after) < len(out) {
			return after, slices.Clone(out[after:]), nil
		}
		if over {
			return 0, nil, ErrEnded
		}
		select {
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case <-grown:
		}
	}
}

func (s *fakeShell) Input(ctx context.Context, data []byte) error {
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.typed.Write(data)
	return nil
}

func (s *fakeShell) Resize(_ context.Context, size Size) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sizes = append(s.sizes, size)
	return nil
}

func (s *fakeShell) Close(_ context.Context, reason Reason) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes = append(s.closes, reason)
	return nil
}

func (s *fakeShell) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.typed.String()
}

func (s *fakeShell) closed() []Reason {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.closes)
}

type ended struct {
	reason  Reason
	minutes int64
}

type rig struct {
	t      *testing.T
	hub    *Hub
	server *httptest.Server
	owner  atomic.Pointer[Owner]
	now    atomic.Int64

	mu      sync.Mutex
	steps   []string
	ends    []ended
	refused Reason
	broken  error
	logout  context.CancelFunc
}

var person = Owner{User: 1, Login: "login-a", Target: 7}

func newRig(t *testing.T, change func(*Options)) *rig {
	t.Helper()
	r := &rig{t: t}
	r.now.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	o := Options{PerTarget: 4, PerPerson: 8, Every: 10 * time.Millisecond, DrainWait: 200 * time.Millisecond,
		Now: func() time.Time { return time.UnixMilli(r.now.Load()) }}
	if change != nil {
		change(&o)
	}
	r.hub = New(o)
	r.owner.Store(&person)
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hub.Live(w, req, "http", *r.owner.Load(), strings.TrimPrefix(req.URL.Path, "/"))
	}))
	t.Cleanup(func() {
		r.hub.Close()
		r.server.Close()
	})
	return r
}

func (r *rig) step(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append(r.steps, s)
}

func (r *rig) refuse(reason Reason, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refused, r.broken = reason, err
}

func (r *rig) request(owner Owner, id string, shell Shell) Request {
	return Request{
		Owner: owner, Kind: "shell", Label: "home",
		Watch: func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
			watch, cancel := context.WithCancel(ctx)
			r.mu.Lock()
			r.logout = cancel
			r.mu.Unlock()
			return watch, cancel
		},
		Access: func(context.Context) (Reason, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.refused, r.broken
		},
		Record: func() error { r.step("record"); return nil },
		Start: func(context.Context) (string, Shell, error) {
			r.step("start")
			return id, shell, nil
		},
		Ended: func(_ context.Context, reason Reason, minutes int64) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.ends = append(r.ends, ended{reason, minutes})
		},
	}
}

func (r *rig) open(owner Owner, id string, shell Shell) {
	r.t.Helper()
	if got, err := r.hub.Open(r.request(owner, id, shell)); err != nil || got != id {
		r.t.Fatalf("open: %q %v", got, err)
	}
}

func (r *rig) endings() []ended {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ends)
}

func (r *rig) dial(id string, header ...string) (*websocket.Conn, error) {
	r.t.Helper()
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(r.server.URL, "http")+"/"+id, r.server.URL)
	if err != nil {
		r.t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		cfg.Header.Set(header[i], header[i+1])
	}
	return websocket.DialConfig(cfg)
}

func (r *rig) attach(id string, after int64) *websocket.Conn {
	r.t.Helper()
	ws, err := r.dial(id)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = ws.Close() })
	if err := ws.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		r.t.Fatal(err)
	}
	r.send(ws, map[string]any{"op": "attach", "after": after, "cols": 80, "rows": 24})
	return ws
}

func (r *rig) send(ws *websocket.Conn, v any) {
	r.t.Helper()
	if err := websocket.JSON.Send(ws, v); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) next(ws *websocket.Conn) Event {
	r.t.Helper()
	var e Event
	if err := websocket.JSON.Receive(ws, &e); err != nil {
		r.t.Fatal(err)
	}
	return e
}

func (r *rig) want(ws *websocket.Conn, kinds ...string) Event {
	r.t.Helper()
	var e Event
	for _, kind := range kinds {
		if e = r.next(ws); e.Type != kind {
			r.t.Fatalf("got %+v, want %s", e, kind)
		}
	}
	return e
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func TestTheOpeningIsRecordedBeforeTheShellStarts(t *testing.T) {
	r := newRig(t, nil)
	r.open(person, "a", newShell(""))
	if !slices.Equal(r.steps, []string{"record", "start"}) {
		t.Fatal(r.steps)
	}
	req := r.request(person, "b", newShell(""))
	req.Record = func() error { return errors.New("not written") }
	if _, err := r.hub.Open(req); err == nil || len(r.steps) != 2 || len(r.endings()) != 0 {
		t.Fatalf("a shell without its record: %v %v %v", err, r.steps, r.endings())
	}
}

func TestAShellThatDoesNotStartIsRecordedAsEndedAndFreesItsPlace(t *testing.T) {
	r := newRig(t, func(o *Options) { o.PerTarget = 1 })
	for _, c := range []struct {
		err  error
		want Reason
	}{{errors.New("no"), NotStarted}, {ErrUnconfirmed, Unconfirmed}} {
		req := r.request(person, "a", nil)
		req.Start = func(context.Context) (string, Shell, error) { return "", nil, c.err }
		if _, err := r.hub.Open(req); !errors.Is(err, c.err) {
			t.Fatal(err)
		}
		if e := r.endings(); e[len(e)-1] != (ended{c.want, 0}) {
			t.Fatal(e)
		}
	}
	r.open(person, "a", newShell(""))
}

func TestTheLimitsArePerTargetAndPerPerson(t *testing.T) {
	r := newRig(t, func(o *Options) { o.PerTarget, o.PerPerson = 2, 3 })
	r.open(person, "a", newShell(""))
	r.open(person, "b", newShell(""))
	if _, err := r.hub.Open(r.request(person, "c", newShell(""))); !errors.Is(err, ErrLimit) {
		t.Fatalf("a third on one target: %v", err)
	}
	elsewhere := Owner{User: 1, Login: "login-b", Target: 8}
	r.open(elsewhere, "c", newShell(""))
	if _, err := r.hub.Open(r.request(elsewhere, "d", newShell(""))); !errors.Is(err, ErrLimit) {
		t.Fatalf("a fourth of one person: %v", err)
	}
	r.open(Owner{User: 2, Login: "x", Target: 9}, "d", newShell(""))
}

func TestOnlyTheLoginThatOpenedATerminalAttachesToIt(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("hello")
	r.open(person, "a", shell)
	for _, other := range []Owner{{1, "login-b", 7}, {2, "login-a", 7}, {1, "login-a", 8}} {
		r.owner.Store(&other)
		r.want(r.attach("a", 0), "gone")
	}
	for _, c := range [][2]int64{{2, 7}, {1, 8}} {
		if r.hub.End(t.Context(), c[0], c[1], "a", Closed) {
			t.Fatalf("person %d ended it on target %d", c[0], c[1])
		}
	}
	r.owner.Store(&person)
	r.want(r.attach("b", 0), "gone")
	if shell.reads.Load() != 0 || len(shell.sizes) != 0 {
		t.Fatal("a stranger reached the shell")
	}
	if e := r.want(r.attach("a", 2), "ready", "output"); e.Start != 2 || string(e.Data) != "llo" {
		t.Fatal(e)
	}
}

func TestASecondPageTakesTheTerminalOver(t *testing.T) {
	r := newRig(t, nil)
	r.open(person, "a", newShell("hi"))
	first := r.attach("a", 0)
	r.want(first, "ready", "output")
	r.want(r.attach("a", 0), "ready", "output")
	var e Event
	if err := websocket.JSON.Receive(first, &e); err == nil {
		t.Fatalf("the first page still gets %+v", e)
	}
	if len(r.endings()) != 0 {
		t.Fatal("a page that left ended the shell")
	}
}

func TestInputSizeAndClosing(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	r.open(person, "a", shell)
	ws := r.attach("a", 0)
	r.want(ws, "ready", "output")
	r.send(ws, map[string]any{"op": "input", "data": "ls\x03"})
	r.send(ws, map[string]any{"op": "resize", "cols": 90, "rows": 30})
	until(t, "the input and both sizes", func() bool {
		shell.mu.Lock()
		defer shell.mu.Unlock()
		return shell.typed.String() == "ls\x03" && slices.Equal(shell.sizes, []Size{{80, 24}, {90, 30}})
	})
	r.now.Add((3*time.Minute + 59*time.Second).Milliseconds())
	r.send(ws, map[string]any{"op": "close"})
	if e := r.want(ws, "ended"); e.Reason != Closed {
		t.Fatal(e)
	}
	until(t, "the recorded end", func() bool { return slices.Equal(r.endings(), []ended{{Closed, 3}}) })
	if got := shell.closed(); !slices.Equal(got, []Reason{Closed}) {
		t.Fatal(got)
	}
	r.want(r.attach("a", 0), "gone")
}

func TestAFrameThatIsNotValidEndsThePageAndTypesNothing(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	r.open(person, "a", shell)
	for _, bad := range []string{`{"op":"input"}`, `{"op":"input","data":"` + strings.Repeat("x", Chunk+1) + `"}`, `{"op":"resize","cols":0,"rows":5}`,
		`{"op":"resize","cols":1001,"rows":5}`, `{"op":"input","data":"x","folder":"/"}`, `{"op":"run"}`, `nope`, `{"op":"input","data":"x"}{}`} {
		ws := r.attach("a", 0)
		r.want(ws, "ready", "output")
		if err := websocket.Message.Send(ws, bad); err != nil {
			t.Fatal(err)
		}
		var e Event
		if err := websocket.JSON.Receive(ws, &e); err == nil {
			t.Errorf("%.40s: %+v", bad, e)
		}
	}
	if shell.text() != "" || len(r.endings()) != 0 {
		t.Fatalf("typed %q, ended %v", shell.text(), r.endings())
	}
	for _, bad := range []string{`{"op":"open","after":0,"cols":80,"rows":24}`, `{"op":"attach","after":-1,"cols":80,"rows":24}`, `{"op":"attach","after":0,"cols":80,"rows":0}`} {
		ws, err := r.dial("a")
		if err != nil {
			t.Fatal(err)
		}
		if err := websocket.Message.Send(ws, bad); err != nil {
			t.Fatal(err)
		}
		var e Event
		if err := websocket.JSON.Receive(ws, &e); err == nil {
			t.Errorf("%s: %+v", bad, e)
		}
	}
}

func TestAnotherOriginIsRefusedBeforeTheUpgrade(t *testing.T) {
	r := newRig(t, nil)
	r.open(person, "a", newShell("hi"))
	https := "https" + strings.TrimPrefix(r.server.URL, "http")
	for _, h := range [][]string{{"Origin", "https://other.example"}, {"Origin", https}, {"Origin", r.server.URL + "/x"}, {"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}} {
		if ws, err := r.dial("a", h...); err == nil {
			_ = ws.Close()
			t.Errorf("%v was accepted", h)
		}
	}
	w := httptest.NewRecorder()
	r.hub.Live(w, httptest.NewRequest("GET", "http://x/a", nil), "http", person, "a")
	if w.Code != http.StatusForbidden {
		t.Fatalf("no origin: %d", w.Code)
	}
}

func TestEachEndingReachesTheShellThePageAndTheRecord(t *testing.T) {
	for want, end := range map[Reason]func(*rig, *fakeShell){
		SignedOut:      func(r *rig, _ *fakeShell) { r.logout() },
		AnotherAccount: func(r *rig, _ *fakeShell) { r.refuse(AnotherAccount, nil) },
		TurnedOff:      func(r *rig, _ *fakeShell) { r.hub.EndTarget(t.Context(), 1, 7, TurnedOff) },
		Closed:         func(r *rig, _ *fakeShell) { r.hub.End(t.Context(), 1, 7, "a", Closed) },
		ServerStopped:  func(r *rig, _ *fakeShell) { r.hub.Close() },
		Idle:           func(_ *rig, s *fakeShell) { s.finish("", Idle) },
	} {
		for _, attached := range []bool{true, false} {
			t.Run(string(want), func(t *testing.T) {
				r := newRig(t, nil)
				shell := newShell("$ ")
				r.open(person, "a", shell)
				var ws *websocket.Conn
				if attached {
					ws = r.attach("a", 0)
					r.want(ws, "ready", "output")
				}
				end(r, shell)
				if attached {
					if e := r.want(ws, "ended"); e.Reason != want {
						t.Fatal(e)
					}
				}
				until(t, "the recorded end", func() bool { return slices.Equal(r.endings(), []ended{{want, 0}}) })
				if got := shell.closed(); !slices.Equal(got, []Reason{want}) {
					t.Fatal(got)
				}
				if got := r.hub.List(1, 7); len(got) != 0 {
					t.Fatal(got)
				}
			})
		}
	}
}

func TestAFailedAccessCheckKeepsTheShellButTypesNothing(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	r.open(person, "a", shell)
	ws := r.attach("a", 0)
	r.want(ws, "ready", "output")
	r.refuse("", errors.New("busy"))
	r.send(ws, map[string]any{"op": "input", "data": "x"})
	time.Sleep(50 * time.Millisecond)
	r.refuse("", nil)
	if shell.text() != "" || len(r.endings()) != 0 {
		t.Fatalf("typed %q, ended %v", shell.text(), r.endings())
	}
	_ = ws.Close()
	r.want(r.attach("a", 0), "ready", "output")
}

func TestAShellThatEndsByItselfStillShowsItsLastOutput(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	r.open(person, "a", shell)
	ws := r.attach("a", 0)
	r.want(ws, "ready", "output")
	shell.finish("logout\n", Exited)
	if e := r.want(ws, "output"); string(e.Data) != "logout\n" {
		t.Fatal(e)
	}
	if e := r.want(ws, "ended"); e.Reason != Exited {
		t.Fatal(e)
	}
}

func TestAccessLostWhileTheShellStartsEndsIt(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("")
	req := r.request(person, "a", shell)
	req.Start = func(context.Context) (string, Shell, error) {
		r.refuse(AccessLost, nil)
		return "a", shell, nil
	}
	if id, err := r.hub.Open(req); id != "" || !errors.Is(err, ErrAccess) {
		t.Fatalf("%q %v", id, err)
	}
	if got := shell.closed(); !slices.Equal(got, []Reason{AccessLost}) || !slices.Equal(r.endings(), []ended{{AccessLost, 0}}) {
		t.Fatalf("closed %v, ended %v", got, r.endings())
	}
}

func TestTurningOffWaitsForAShellThatIsStarting(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("")
	started, let := make(chan struct{}), make(chan struct{})
	req := r.request(person, "a", shell)
	req.Start = func(context.Context) (string, Shell, error) {
		close(started)
		<-let
		return "a", shell, nil
	}
	opened := make(chan error, 1)
	go func() {
		_, err := r.hub.Open(req)
		opened <- err
	}()
	<-started
	off := make(chan struct{})
	go func() {
		r.hub.EndTarget(context.Background(), 1, 7, TurnedOff)
		close(off)
	}()
	select {
	case <-off:
		t.Fatal("it answered before the starting shell was closed")
	case <-time.After(50 * time.Millisecond):
	}
	close(let)
	<-off
	if got := shell.closed(); !slices.Equal(got, []Reason{TurnedOff}) {
		t.Fatal(got)
	}
	if err := <-opened; err == nil {
		t.Fatal("the opening said yes")
	}
}

func TestTheProofIsPerLoginAndTargetAndIsForgottenWithTheTarget(t *testing.T) {
	r := newRig(t, nil)
	if r.hub.Proved(person) {
		t.Fatal("proved before anything")
	}
	r.hub.Prove(person)
	if !r.hub.Proved(person) || r.hub.Proved(Owner{1, "login-b", 7}) || r.hub.Proved(Owner{1, "login-a", 8}) || r.hub.Proved(Owner{2, "login-a", 7}) {
		t.Fatal("the proof reaches another login, target or person")
	}
	r.hub.EndTarget(t.Context(), 1, 7, TurnedOff)
	if r.hub.Proved(person) {
		t.Fatal("the proof outlived turning it off")
	}
	r.hub.Prove(person)
	for i := range int64(proofsPerPerson) {
		r.hub.Prove(Owner{1, "login-a", 100 + i})
	}
	if r.hub.Proved(person) || len(r.hub.proofs[1]) != proofsPerPerson {
		t.Fatal("the proofs of one person grow without end")
	}
	r.hub.Prove(Owner{User: 1, Target: 7})
	if r.hub.Proved(Owner{User: 1, Target: 7}) {
		t.Fatal("a proof without a login counts")
	}
}

func TestPagesLeaveAndShellsCloseBeforeTheHubIsClosed(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	shell.hold = make(chan struct{})
	r.open(person, "a", shell)
	ws := r.attach("a", 0)
	r.want(ws, "ready", "output")
	r.send(ws, map[string]any{"op": "input", "data": "x"})
	r.hub.Close()
	if !slices.Equal(r.endings(), []ended{{ServerStopped, 0}}) {
		t.Fatal(r.endings())
	}
	if _, err := r.hub.Open(r.request(person, "b", newShell(""))); !errors.Is(err, ErrStop) {
		t.Fatal(err)
	}
}

func TestUnknownNamesWhatNoOpeningCanExplain(t *testing.T) {
	r := newRig(t, nil)
	r.open(person, "a", newShell(""))
	if got := r.hub.Unknown(7, []string{"a", "b"}); !slices.Equal(got, []string{"b"}) {
		t.Fatal(got)
	}
	if got := r.hub.Unknown(8, []string{"a"}); !slices.Equal(got, []string{"a"}) {
		t.Fatal("a terminal of another target counts as this one's")
	}
	req := r.request(person, "c", newShell(""))
	inner := r.request(person, "d", newShell(""))
	req.Record = func() error {
		inner.Record = func() error {
			if got := r.hub.Unknown(7, []string{"b"}); got != nil {
				t.Errorf("another opening may have started %v", got)
			}
			return nil
		}
		_, err := r.hub.Open(inner)
		return err
	}
	if _, err := r.hub.Open(req); err != nil {
		t.Fatal(err)
	}
}

func TestAnIDThatIsAlreadyInUseIsNotHandedOutTwice(t *testing.T) {
	r := newRig(t, nil)
	r.open(person, "a", newShell("mine"))
	again := newShell("theirs")
	if _, err := r.hub.Open(r.request(person, "a", again)); !errors.Is(err, ErrUnconfirmed) {
		t.Fatal(err)
	}
	if got := again.closed(); !slices.Equal(got, []Reason{Failed}) {
		t.Fatalf("the second shell was left alone: %v", got)
	}
	if e := r.want(r.attach("a", 0), "ready", "output"); string(e.Data) != "mine" {
		t.Fatal(e)
	}
}

func TestAShellThatTakesLongToEndStillSaysWhy(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	shell.slow = 100 * time.Millisecond
	r.open(person, "a", shell)
	ws := r.attach("a", 0)
	r.want(ws, "ready", "output")
	shell.finish("", Idle)
	if e := r.want(ws, "ended"); e.Reason != Idle {
		t.Fatal(e)
	}
}

func TestTheMinutesCountTheTimeTheMachineSlept(t *testing.T) {
	base := time.Now()
	var asleep atomic.Bool
	r := newRig(t, func(o *Options) {
		o.Now = func() time.Time {
			if asleep.Load() {
				return base.Round(0).Add(8 * time.Hour)
			}
			return base
		}
	})
	r.open(person, "a", newShell(""))
	for t := range r.hub.open {
		if t.opened != t.opened.Round(0) {
			r.t.Fatal("the opening keeps the clock that stops while the machine sleeps")
		}
	}
	asleep.Store(true)
	r.hub.End(t.Context(), 1, 7, "a", Closed)
	if got := r.endings(); !slices.Equal(got, []ended{{Closed, 480}}) {
		t.Fatal(got)
	}
}

func TestAnOpeningThatIsCutShortSaysWhy(t *testing.T) {
	for want, cut := range map[error]func(*rig){
		ErrLogin: func(r *rig) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.logout()
		},
		ErrStop:  func(r *rig) { r.hub.end(ending{ServerStopped}) },
		ErrEnded: func(r *rig) { go r.hub.EndTarget(context.Background(), 1, 7, TurnedOff) },
	} {
		r := newRig(t, nil)
		req := r.request(person, "a", newShell(""))
		req.Record = func() error {
			cut(r)
			until(t, "the cut is noticed", func() bool {
				return len(r.hub.matching(func(o *terminal) bool { return o.ctx.Err() != nil })) == 1
			})
			return nil
		}
		if _, err := r.hub.Open(req); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
		if got := r.endings(); !slices.Equal(got, []ended{{NotStarted, 0}}) {
			t.Errorf("%v: %v", want, got)
		}
	}
}

func TestStoppingDoesNotWaitForASlowStart(t *testing.T) {
	r := newRig(t, func(o *Options) { o.StartWait = time.Minute })
	started := make(chan struct{})
	req := r.request(person, "a", nil)
	req.Start = func(ctx context.Context) (string, Shell, error) {
		close(started)
		<-ctx.Done()
		return "", nil, ErrUnconfirmed
	}
	go func() { _, _ = r.hub.Open(req) }()
	<-started
	begun := time.Now()
	r.hub.Close()
	if took := time.Since(begun); took > 2*lastStartWait {
		t.Fatalf("stopping took %v", took)
	}
	if got := r.endings(); !slices.Equal(got, []ended{{Unconfirmed, 0}}) {
		t.Fatal(got)
	}
}

func TestAnOpenTerminalKeepsNothingOfTheRequestThatOpenedIt(t *testing.T) {
	r := newRig(t, nil)
	r.open(person, "a", newShell(""))
	for _, o := range r.hub.matching(func(*terminal) bool { return true }) {
		if o.req.Record != nil || o.req.Start != nil || o.req.Watch != nil {
			t.Fatal("the request, with its password, is kept as long as the shell runs")
		}
	}
}

func TestOpeningsAtOnceReadEachOthersNamesSafely(t *testing.T) {
	r := newRig(t, func(o *Options) { o.PerTarget, o.PerPerson = 64, 64 })
	var all sync.WaitGroup
	for i := range 32 {
		all.Go(func() {
			req := r.request(person, "shell-"+strconv.Itoa(i), newShell(""))
			req.Record = func() error {
				r.hub.Unknown(7, []string{"x"})
				return nil
			}
			if _, err := r.hub.Open(req); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
}

type endedShell struct{ *fakeShell }

func (s endedShell) Resize(ctx context.Context, size Size) error {
	if size.Cols == 80 {
		return s.fakeShell.Resize(ctx, size)
	}
	s.finish("logout\n", Exited)
	return ErrEnded
}

func TestAResizeThatMeetsTheEndStillShowsTheLastOutputAndTheReason(t *testing.T) {
	r := newRig(t, nil)
	shell := newShell("$ ")
	shell.slow = 50 * time.Millisecond
	r.open(person, "a", endedShell{shell})
	ws := r.attach("a", 0)
	r.want(ws, "ready", "output")
	r.send(ws, map[string]any{"op": "resize", "cols": 90, "rows": 30})
	if e := r.want(ws, "output"); string(e.Data) != "logout\n" {
		t.Fatal(e)
	}
	if e := r.want(ws, "ended"); e.Reason != Exited {
		t.Fatal(e)
	}
}

func TestWhatFollowsATerminalKeepsNoSlotAndNoEndingWaiting(t *testing.T) {
	r := newRig(t, func(o *Options) { o.PerTarget = 1 })
	shell, started, held := newShell(""), make(chan struct{}), make(chan struct{})
	req := r.request(person, "a", shell)
	req.After = func(context.Context) {
		if len(r.endings()) != 1 {
			t.Error("it ran before the ending was recorded")
		}
		close(started)
		<-held
	}
	if _, err := r.hub.Open(req); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if !r.hub.End(ctx, person.User, person.Target, "a", Closed) || ctx.Err() != nil {
		t.Fatal("the ending waited for what follows it")
	}
	<-started
	r.open(person, "b", newShell(""))
	closed := make(chan struct{})
	go func() {
		r.hub.Close()
		close(closed)
	}()
	until(t, "the open terminal ends", func() bool { return len(r.endings()) == 2 })
	select {
	case <-closed:
		t.Fatal("the hub closed while something still ran")
	case <-time.After(50 * time.Millisecond):
	}
	close(held)
	<-closed
}
