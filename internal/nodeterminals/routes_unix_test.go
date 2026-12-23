//go:build linux || darwin

package nodeterminals

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/ptyio"
	"taskto.ai/taskto/internal/shellterm"
)

func (r *rig) wants(what string, got reply, status int, code string) {
	r.t.Helper()
	if got.status != status || got.Code != code {
		r.t.Errorf("%s: %d %q (%s), want %d %q", what, got.status, got.Code, strings.TrimSpace(got.body), status, code)
	}
}

func TestAShellIsDrivenThroughTheRoutes(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	if got := r.typed(id, 1, "echo in-$((40+2))-$(pwd)\n"); got.status != http.StatusOK || got.body != `{"seq":1,"taken":25}`+"\n" {
		t.Fatalf("input: %d %s", got.status, got.body)
	}
	seen, after := r.until(id, "in-42-"+r.home)
	if got := r.output(id, after); got.status != http.StatusOK || got.start+int64(len(got.body)) < after {
		t.Fatalf("a quiet terminal: %d %q at %d after %q", got.status, got.body, got.start, seen)
	}
	if got := r.do("POST", "/terminals/"+id+"/resize", `{"user":7,"cols":101,"rows":41}`); got.status != http.StatusNoContent {
		t.Fatalf("resize: %d %s", got.status, got.body)
	}
	r.typed(id, 2, "stty size\n")
	r.until(id, "41 101")
	if list := r.list(); !list.On || len(list.Terminals) != 1 || list.Terminals[0] != (Info{ID: id, Kind: KindShell}) {
		t.Fatalf("the list is %+v", list)
	}
	if got := r.do("POST", "/terminals/"+id+"/close", `{"user":7}`); got.status != http.StatusOK || got.body != `{"reason":"closed"}`+"\n" {
		t.Fatalf("close: %d %s", got.status, got.body)
	}
	r.endsFor(id, shellterm.Closed)
	if got := r.output(id, 0); got.Code != "ended" || got.Reason != shellterm.Closed || got.status != http.StatusGone {
		t.Fatalf("output after the close: %d %s", got.status, got.body)
	}
	if list := r.list(); len(list.Terminals) != 0 {
		t.Fatalf("a closed terminal is listed: %+v", list)
	}
}

func TestAShellThatExitsShowsItsLastWordsAndThenSaysItEnded(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	r.typed(id, 1, "echo bye-$((1+1)); exit\n")
	r.endsFor(id, shellterm.Exited)
	_, after := r.until(id, "bye-2")
	for {
		got := r.output(id, after)
		if got.status != http.StatusOK {
			if got.Code != "ended" || got.Reason != shellterm.Exited {
				t.Fatalf("%d %s", got.status, got.body)
			}
			return
		}
		after = got.start + int64(len(got.body))
	}
}

func TestASharedFolderIsWhereTheShellStartsAndNoWall(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	got := r.do("POST", "/terminals", strings.Replace(openHome, `"home"`, `"`+shared+`"`, 1))
	if got.status != http.StatusOK {
		t.Fatalf("%d %s", got.status, got.body)
	}
	id := r.list().Terminals[0].ID
	r.typed(id, 1, "echo at-$(pwd); cd ..; echo now-$(pwd)-end\n")
	seen, _ := r.until(id, "now-"+r.home+"-end")
	if !strings.Contains(seen, "at-"+r.folder) {
		t.Fatalf("the shell did not start in the folder: %q", seen)
	}
}

func TestTheServerCannotSendAProgramAPathOrAVariable(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	with := func(old, new string) string { return strings.Replace(openHome, old, new, 1) }
	for name, body := range map[string]string{
		"a program":        with(`{`, `{"program":"/bin/sh",`),
		"a variable":       with(`{`, `{"env":["A=b"],`),
		"a path":           with(`{`, `{"path":"/etc",`),
		"an id":            with(`{`, `{"id":"00112233445566778899aabbccddeeff",`),
		"a path as folder": with(`"home"`, `"/etc"`),
		"a relative one":   with(`"home"`, `"../x"`),
		"no folder":        with(`"folder":"home",`, ``),
		"another word":     with(`"home"`, `"Home"`),
		"no kind":          with(`"kind":"shell",`, ``),
		"another kind":     with(`"shell"`, `"command"`),
		"a cli of a shell": with(`{`, `{"cli":"claude",`),
		"a slot":           with(`{`, `{"slot":1,`),
		"no size":          with(`,"cols":90,"rows":30`, ``),
		"a huge size":      with(`90`, `1001`),
		"a repeated key":   with(`{`, `{"user":7,`),
		"two values":       openHome + openHome,
		"another person":   with(`7`, `8`),
		"nothing":          "",
	} {
		r.wants(name, r.do("POST", "/terminals", body), http.StatusBadRequest, "invalid")
	}
	r.wants("a query", r.do("POST", "/terminals?user=7", openHome), http.StatusBadRequest, "invalid")
	r.wants("a sign-in", r.do("POST", "/terminals", with(`"shell"`, `"sign_in","cli":"claude","slot":1`)), http.StatusNotImplemented, "kind_unsupported")
	if n := r.opens.Load(); n != 0 || len(r.list().Terminals) != 0 {
		t.Fatalf("%d refused requests reached a folder", n)
	}
}

func TestOnlyThePairedAccountIsAnswered(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	requests := []struct{ method, path, body string }{
		{"GET", "/terminals?user=7", ""},
		{"POST", "/terminals", openHome},
		{"GET", "/terminals/" + id + "/output?user=7&after=0", ""},
		{"POST", "/terminals/" + id + "/input?user=7&seq=1", "x"},
		{"POST", "/terminals/" + id + "/resize", `{"user":7,"cols":10,"rows":10}`},
		{"POST", "/terminals/" + id + "/renew", `{"user":7}`},
		{"POST", "/terminals/" + id + "/close", `{"user":7}`},
	}
	for _, q := range requests {
		for _, who := range []string{"", strings.Repeat("f", 32)} {
			r.wants(q.method+" "+q.path+" as "+who, r.as(who, q.method, q.path, q.body), http.StatusBadRequest, "invalid")
		}
		other := func(s string) string {
			return strings.NewReplacer("user=7", "user=8", `"user":7`, `"user":8`).Replace(s)
		}
		r.wants(q.path+" for another user", r.do(q.method, other(q.path), other(q.body)), http.StatusBadRequest, "invalid")
	}
	if list := r.list(); len(list.Terminals) != 1 {
		t.Fatalf("a refused request changed the terminals: %+v", list)
	}
	if got := r.typed(id, 1, "true\n"); got.status != http.StatusOK {
		t.Fatalf("a refused request used the first number: %s", got.body)
	}
}

func TestWithTheSwitchOffTheNodeRefusesWhateverTheServerAsks(t *testing.T) {
	t.Parallel()
	for name, off := range map[string]func(*rig){
		"off":        func(r *rig) { r.on.Store(false) },
		"unreadable": func(r *rig) { r.broken.Store(true) },
	} {
		r := newRig(t, nil)
		off(r)
		id := strings.Repeat("a", 32)
		r.wants(name+": open", r.do("POST", "/terminals", openHome), http.StatusForbidden, "terminals_off")
		r.wants(name+": output", r.output(id, 0), http.StatusForbidden, "terminals_off")
		r.wants(name+": input", r.typed(id, 1, "x"), http.StatusForbidden, "terminals_off")
		r.wants(name+": resize", r.do("POST", "/terminals/"+id+"/resize", `{"user":7,"cols":1,"rows":1}`), http.StatusForbidden, "terminals_off")
		r.wants(name+": renew", r.do("POST", "/terminals/"+id+"/renew", `{"user":7}`), http.StatusForbidden, "terminals_off")
		r.wants(name+": close", r.do("POST", "/terminals/"+id+"/close", `{"user":7}`), http.StatusForbidden, "terminals_off")
		if list := r.list(); list.On || r.opens.Load() != 0 {
			t.Fatalf("%s: %+v, %d folders opened", name, list, r.opens.Load())
		}
	}
}

func TestNoRouteSetsTheSwitch(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.on.Store(false)
	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		if got := r.do(method, "/terminals?user=7", `{"user":7,"on":true}`); got.status != http.StatusMethodNotAllowed {
			t.Errorf("%s /terminals: %d", method, got.status)
		}
	}
	r.wants("a switch in an open", r.do("POST", "/terminals", `{"user":7,"on":true}`), http.StatusForbidden, "terminals_off")
	if r.list().On {
		t.Fatal("the switch is on")
	}
}

func TestTurningTheSwitchOffEndsTheShellsWithNoRequest(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	r.on.Store(false)
	r.endsFor(id, EndedOff)
}

func TestASwitchThatCannotBeReadEndsTheShells(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	r.broken.Store(true)
	r.endsFor(id, EndedOff)
}

func TestAShellOpeningWhileItsSwitchGoesOffNeverStays(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *Config) { c.Check = time.Hour })
	r.onOpen = func() { r.on.Store(false) }
	r.wants("the open", r.do("POST", "/terminals", openHome), http.StatusForbidden, "terminals_off")
	if left := r.terminals.cfg.Engine.Running(); len(left) != 0 {
		t.Fatalf("%d shells are left", len(left))
	}
}

func TestAShellOpeningWhileEverythingEndsNeverStays(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *Config) { c.Check = time.Hour })
	r.onOpen = func() { r.terminals.endAll(EndedNoGrant) }
	r.wants("the open", r.do("POST", "/terminals", openHome), http.StatusConflict, "closed")
	if left := r.terminals.cfg.Engine.Running(); len(left) != 0 {
		t.Fatalf("%d shells are left", len(left))
	}
}

func TestAShellTheServerForgetsEndsAfterItsLease(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	asked, forgotten := r.open(), r.open()
	r.clock.add(Lease - time.Second)
	r.staysOpen(forgotten)
	if got := r.do("POST", "/terminals/"+asked+"/renew", `{"user":7}`); got.status != http.StatusNoContent {
		t.Fatalf("renew: %d %s", got.status, got.body)
	}
	r.list()
	r.clock.add(time.Second)
	r.endsFor(forgotten, EndedLease)
	r.staysOpen(asked)
	got := r.do("POST", "/terminals/"+forgotten+"/renew", `{"user":7}`)
	if r.wants("renewing an ended one", got, http.StatusGone, "ended"); got.Reason != EndedLease {
		t.Fatalf("the reason is %q", got.Reason)
	}
}

func TestEveryRequestThatNamesAShellRenewsItsLease(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	for i, ask := range []func() reply{
		func() reply { return r.output(id, 0) },
		func() reply { return r.typed(id, 1, "true\n") },
		func() reply { return r.do("POST", "/terminals/"+id+"/resize", `{"user":7,"cols":80,"rows":24}`) },
	} {
		r.clock.add(Lease - time.Second)
		if got := ask(); got.status >= 400 {
			t.Fatalf("request %d: %d %s", i, got.status, got.body)
		}
		r.staysOpen(id)
	}
	r.clock.add(Lease)
	r.endsFor(id, EndedLease)
}

func TestTheLeaseCountsTheTimeAComputerSlept(t *testing.T) {
	t.Parallel()
	start := time.Now()
	asked := at(start)
	if asked.since(asked) != 0 {
		t.Fatal("no time has passed")
	}
	woken := moment{awake: start.Add(time.Second), wall: start.Round(0).Add(time.Hour)}
	if got := woken.since(asked); got != time.Hour {
		t.Fatalf("an hour asleep counts as %s", got)
	}
	s := &session{asked: asked}
	if !s.overdue(woken) {
		t.Fatal("a shell whose lease ran out in a sleep goes on")
	}
}

func TestARepeatedInputTypesNothingTwice(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	first := r.typed(id, 1, "echo one >> typed\n")
	again := r.typed(id, 1, "echo one >> typed\n")
	if first.status != http.StatusOK || again.status != http.StatusOK || again.body != first.body {
		t.Fatalf("%d %s then %d %s", first.status, first.body, again.status, again.body)
	}
	for what, got := range map[string]reply{
		"the same number with other bytes": r.typed(id, 1, "echo two >> typed\n"),
		"a skipped number":                 r.typed(id, 3, "echo three >> typed\n"),
	} {
		r.wants(what, got, http.StatusConflict, "sequence")
		if got.Seq == nil || *got.Seq != 1 {
			t.Errorf("%s: the last number is not said: %s", what, got.body)
		}
	}
	r.wants("number 0", r.typed(id, 0, "x"), http.StatusBadRequest, "invalid")
	r.typed(id, 2, "echo done-$((2+2))\n")
	r.until(id, "done-4")
	r.wants("an old number", r.typed(id, 1, "echo one >> typed\n"), http.StatusConflict, "sequence")
	if raw, err := os.ReadFile(filepath.Join(r.home, "typed")); err != nil || string(raw) != "one\n" {
		t.Fatalf("the shell ran %q, %v", raw, err)
	}
}

func TestTheSameInputSentTwiceAtOnceIsTypedOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	var sending sync.WaitGroup
	for range 8 {
		sending.Go(func() {
			if got := r.typed(id, 1, "echo one >> typed\n"); got.status != http.StatusOK {
				t.Errorf("%d %s", got.status, got.body)
			}
		})
	}
	sending.Wait()
	r.typed(id, 2, "echo done-$((2+2))\n")
	r.until(id, "done-4")
	if raw, _ := os.ReadFile(filepath.Join(r.home, "typed")); string(raw) != "one\n" {
		t.Fatalf("the shell ran %q", raw)
	}
}

func TestBadNumbersSizesAndPiecesAreRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	at := "/terminals/" + id
	r.wants("no cursor", r.do("GET", at+"/output?user=7", ""), http.StatusBadRequest, "invalid")
	r.wants("a negative cursor", r.do("GET", at+"/output?user=7&after=-1", ""), http.StatusBadRequest, "invalid")
	r.wants("two cursors", r.do("GET", at+"/output?user=7&after=0&after=1", ""), http.StatusBadRequest, "invalid")
	r.wants("another word", r.do("GET", at+"/output?user=7&after=0&x=1", ""), http.StatusBadRequest, "invalid")
	r.wants("a cursor ahead", r.output(id, 1<<40), http.StatusConflict, "cursor")
	r.wants("no input", r.typed(id, 1, ""), http.StatusBadRequest, "invalid")
	r.wants("too much input", r.typed(id, 1, strings.Repeat("x", ptyio.Chunk+1)), http.StatusBadRequest, "invalid")
	r.wants("no width", r.do("POST", at+"/resize", `{"user":7,"cols":0,"rows":5}`), http.StatusBadRequest, "invalid")
	r.wants("another terminal", r.output(strings.Repeat("a", 32), 0), http.StatusNotFound, "not_found")
}

func TestAFifthShellAndAGoneFolderAreRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	if err := os.Remove(r.folder); err != nil {
		t.Fatal(err)
	}
	r.wants("a gone folder", r.do("POST", "/terminals", strings.Replace(openHome, `"home"`, `"`+shared+`"`, 1)), http.StatusNotFound, "folder_gone")
	for range shellterm.MaxOpen {
		r.open()
	}
	r.wants("one more", r.do("POST", "/terminals", openHome), http.StatusConflict, "limit")
}

type fakeLink struct{ stopped, grants, done chan struct{} }

func newFakeLink() fakeLink {
	return fakeLink{make(chan struct{}), make(chan struct{}, 1), make(chan struct{})}
}

func (l fakeLink) Stopped() <-chan struct{}      { return l.stopped }
func (l fakeLink) WatchNoGrant() <-chan struct{} { return l.grants }
func (l fakeLink) Done() <-chan struct{}         { return l.done }

func TestALostGrantEndsTheShellsAndLeavesTheComputerUsable(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	link := newFakeLink()
	r.terminals.Watch(link)
	id := r.open()
	link.grants <- struct{}{}
	r.endsFor(id, EndedNoGrant)
	r.staysOpen(r.open())
}

func TestARemovedComputerEndsItsShellsAndOpensNoMore(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	link := newFakeLink()
	r.terminals.Watch(link)
	id := r.open()
	close(link.stopped)
	r.endsFor(id, EndedRemoved)
	r.wants("an open afterwards", r.do("POST", "/terminals", openHome), http.StatusConflict, "closed")
}

func TestClosingEndsEveryShell(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	terminals := []*shellterm.Terminal{}
	for range 2 {
		terminal, _ := r.terminals.cfg.Engine.Get(r.open())
		terminals = append(terminals, terminal)
	}
	r.close()
	for _, terminal := range terminals {
		select {
		case <-terminal.Done():
		default:
			t.Fatal("a shell outlived the node")
		}
	}
	r.wants("an open afterwards", r.do("POST", "/terminals", openHome), http.StatusConflict, "closed")
}

func TestALeaseThatRanOutIsNotRevivedByALateRequest(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *Config) { c.Check = time.Hour })
	id := r.open()
	r.clock.add(Lease)
	got := r.do("POST", "/terminals/"+id+"/renew", `{"user":7}`)
	if r.wants("a renewal that comes too late", got, http.StatusGone, "ended"); got.Reason != EndedLease {
		t.Fatalf("the reason is %q", got.Reason)
	}
	r.endsFor(id, EndedLease)
	r.wants("input afterwards", r.typed(id, 1, "x"), http.StatusGone, "ended")
}

func TestAnyRequestWithTheSwitchOffEndsTheShellsBeforeItIsAnswered(t *testing.T) {
	t.Parallel()
	for what, ask := range map[string]func(*rig) reply{
		"a bad open": func(r *rig) reply { return r.do("POST", "/terminals", `{}`) },
		"an open":    func(r *rig) reply { return r.do("POST", "/terminals", openHome) },
		"the list": func(r *rig) reply {
			r.list()
			return reply{status: http.StatusForbidden, Refusal: Refusal{Code: "terminals_off"}}
		},
	} {
		r := newRig(t, func(c *Config) { c.Check = time.Hour })
		terminal, _ := r.terminals.cfg.Engine.Get(r.open())
		r.on.Store(false)
		r.wants(what, ask(r), http.StatusForbidden, "terminals_off")
		select {
		case <-terminal.Done():
		default:
			t.Errorf("%s is answered while a shell runs", what)
		}
	}
}

func TestAnUpdateWaitsForTheShellsAndHoldsNewOnesOff(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.onOpen = func() {
		if _, ok := r.terminals.Quiesce(); ok {
			t.Error("the program may be replaced under an opening shell")
		}
	}
	id := r.open()
	r.onOpen = nil
	if _, ok := r.terminals.Quiesce(); ok {
		t.Fatal("the program may be replaced under an open shell")
	}
	r.do("POST", "/terminals/"+id+"/close", `{"user":7}`)
	release, ok := r.terminals.Quiesce()
	if !ok {
		t.Fatal("a computer with no shell is not idle")
	}
	r.wants("an open during the update", r.do("POST", "/terminals", openHome), http.StatusConflict, "busy")
	release()
	r.open()
}

func TestARunawayProgramKeepsOnlyTheLastPiecesAndMarksTheGap(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	r.typed(id, 1, "yes | head -c 2000000; echo; echo over-$((3+3)); touch flooded\n")
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(r.home, "flooded")); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the flood did not end")
		}
	}
	r.staysOpen(id)
	got := r.output(id, 0)
	if got.status != http.StatusOK || got.start == 0 || len(got.body) > ptyio.Chunk {
		t.Fatalf("%d: %d bytes from %d", got.status, len(got.body), got.start)
	}
	if seen, _ := r.until(id, "over-6"); len(seen) > ptyio.HistorySize+2*ptyio.Chunk {
		t.Fatalf("%d bytes were kept", len(seen))
	}
}

type loudLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *loudLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func TestNothingTypedShownOrOpenedIsLogged(t *testing.T) {
	out := &loudLog{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(before)
	r := newRig(t, nil)
	id := r.open()
	r.typed(id, 1, "echo marker-$((50+5))\n")
	r.until(id, "marker-55")
	r.typed(id, 5, "marker-typed")
	r.do("POST", "/terminals", `{"marker":1}`)
	r.on.Store(false)
	r.endsFor(id, EndedOff)
	slog.Info("the log works")
	out.mu.Lock()
	defer out.mu.Unlock()
	log := out.buf.String()
	if !strings.Contains(log, "the log works") {
		t.Fatal("the log was not read")
	}
	for _, secret := range []string{"marker", id, r.home} {
		if strings.Contains(log, secret) {
			t.Errorf("the log holds %q:\n%s", secret, log)
		}
	}
}

func TestAnOpeningWhoseCallerLeftIsEnded(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *Config) { c.Check = time.Hour })
	ctx, cancel := context.WithCancel(t.Context())
	r.onOpen = cancel
	if _, err := r.terminals.start(ctx, Home, ptyio.Size{Cols: 80, Rows: 24}); err == nil {
		t.Fatal("a shell opened for nobody")
	}
	if left := r.terminals.cfg.Engine.Running(); len(left) != 0 {
		t.Fatalf("%d shells are left", len(left))
	}
}

func TestInputTheShellDoesNotReadSaysHowMuchWasTaken(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.open()
	r.typed(id, 1, "stty raw -echo; echo ready-$((1+2)); sleep 60\n")
	r.until(id, "ready-3")
	piece := strings.Repeat("x", ptyio.Chunk)
	for seq := 2; seq < 20; seq++ {
		got := r.typed(id, seq, piece)
		if got.status != http.StatusOK {
			t.Fatalf("%d %s", got.status, got.body)
		}
		if got.body != fmt.Sprintf("{\"seq\":%d,\"taken\":%d}\n", seq, len(piece)) {
			if again := r.typed(id, seq, piece); again.body != got.body {
				t.Fatalf("the repeat says %s, not %s", again.body, got.body)
			}
			return
		}
	}
	t.Fatal("a shell that reads nothing took everything")
}
