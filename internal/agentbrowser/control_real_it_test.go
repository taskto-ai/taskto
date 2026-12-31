//go:build unix

package agentbrowser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

const typedPage = `<!doctype html><title>TAB</title><style>input{position:fixed;inset:0;font-size:2rem}</style>
	<input autofocus aria-label="Secret">
	<script>document.querySelector('input').oninput=e=>navigator.sendBeacon('/typed/TAB',e.target.value)</script>`

const opensWindows = `<script>
	addEventListener('click',()=>setTimeout(()=>open('/popup'),3000))
</script>`

const opensWindowsUnasked = `<!doctype html><title>restless</title><p>Restless<script>setInterval(()=>open('/unasked'),500)</script>`

const wakesLate = `<!doctype html><title>late</title><input aria-label="Late"><script>
	let state=''
	const hang=()=>{if(state==='armed'){state='hung';for(const end=Date.now()+12000;Date.now()<end;);}}
	const next=new MessageChannel
	next.port1.onmessage=hang
	addEventListener('input',()=>{state='armed';next.port2.postMessage('');requestAnimationFrame(hang)})
	addEventListener('keydown',()=>{if(state==='hung')open('/popup');state=''})
</script>`

type typedSite struct {
	*httptest.Server
	mu    sync.Mutex
	typed map[string]string
	seen  map[string]int
}

func newTypedSite(t *testing.T) *typedSite {
	t.Helper()
	s := &typedSite{typed: map[string]string{}, seen: map[string]int{}}
	mux := http.NewServeMux()
	for _, tab := range []string{"mine", "other", "popup", "unasked"} {
		page := strings.ReplaceAll(typedPage, "TAB", tab)
		if tab == "other" {
			page += opensWindows
		}
		mux.HandleFunc("GET /"+tab, func(w http.ResponseWriter, _ *http.Request) {
			s.mu.Lock()
			s.seen[tab]++
			s.mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, page)
		})
	}
	mux.HandleFunc("GET /restless", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, opensWindowsUnasked)
	})
	mux.HandleFunc("GET /late", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, wakesLate)
	})
	mux.HandleFunc("POST /typed/{tab}", func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		if tab := r.PathValue("tab"); len(body) > len(s.typed[tab]) {
			s.typed[tab] = string(body)
		}
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *typedSite) in(tab string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.typed[tab]
}

func (s *typedSite) opened(tab string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen[tab]
}

type vncKeys struct {
	t  *testing.T
	ws *websocket.Conn
}

func (v vncKeys) read(n int) []byte {
	v.t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(v.ws, b); err != nil {
		v.t.Fatal(err)
	}
	return b
}

func (v vncKeys) send(b ...byte) {
	v.t.Helper()
	if _, err := v.ws.Write(b); err != nil {
		v.t.Fatal(err)
	}
}

func (v vncKeys) begin() {
	v.t.Helper()
	v.read(12)
	v.send([]byte("RFB 003.008\n")...)
	v.read(int(v.read(1)[0]))
	v.send(1)
	if result := binary.BigEndian.Uint32(v.read(4)); result != 0 {
		v.t.Fatalf("the VNC server refused: %d", result)
	}
	v.send(1)
	name := v.read(24)
	v.read(int(binary.BigEndian.Uint32(name[20:])))
}

func (v vncKeys) key(k byte, down bool) {
	v.t.Helper()
	pressed := byte(0)
	if down {
		pressed = 1
	}
	v.send(4, pressed, 0, 0, 0, 0, 0, k)
}

func (v vncKeys) tap(k byte) {
	v.t.Helper()
	v.key(k, true)
	v.key(k, false)
}

var secretField = regexp.MustCompile(`\[(e\d+)\] input`)

type realTyping struct {
	t     *testing.T
	e     *env
	m     *browser.Manager
	owner *client
	site  *typedSite
}

func newRealTyping(t *testing.T) *realTyping {
	t.Helper()
	if os.Getenv("TASKTO_BROWSER_IT") != "1" {
		t.Skip("a real browser test: set TASKTO_BROWSER_IT=1 to run it")
	}
	bins := browser.FindBins(os.Getenv("TASKTO_BROWSER_CHROMIUM"))
	if bins[browser.Chromium] == "" || bins[browser.Xvfb] == "" || bins[browser.X11vnc] == "" {
		t.Fatalf("TASKTO_BROWSER_IT=1 but the programs aren't all installed: %v", bins)
	}
	root, err := os.MkdirTemp("/tmp", "b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	home := func(a cliowner.Account) (string, error) { return filepath.Join(root, fmt.Sprintf("h%d", a.User)), nil }
	m := browser.NewManager(browser.Config{
		Host:      &browser.LocalHost{Root: root, Home: home, Bins: bins, Path: os.Getenv("PATH")},
		NoSandbox: os.Geteuid() == 0, StartTimeout: 60 * time.Second,
	})
	t.Cleanup(m.Close)

	e := newEnv(t, m, nil)
	e.svc.times.wait = 100 * time.Millisecond
	owner, _ := e.setup()
	site := newTypedSite(t)
	return &realTyping{t, e, m, owner, site}
}

func (r *realTyping) tool(limit time.Duration, name string, args map[string]any) (map[string]any, error) {
	raw, _ := json.Marshal(args)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	res, err := r.e.svc.Call(ctx, 1, r.owner.id, 1, name, raw)
	out, _ := res.(map[string]any)
	return out, err
}

func (r *realTyping) open(name string) string {
	r.t.Helper()
	res, err := r.tool(time.Minute, "browser_open", map[string]any{"url": r.site.URL + "/" + name})
	if err != nil {
		r.t.Fatal(err)
	}
	return res["tab"].(*browser.Tab).ID
}

func (r *realTyping) field(tab string) string {
	r.t.Helper()
	snap, err := r.tool(time.Minute, "browser_snapshot", map[string]any{"tab": tab})
	if err != nil {
		r.t.Fatal(err)
	}
	found := secretField.FindStringSubmatch(snap["snapshot"].(string))
	if found == nil {
		r.t.Fatalf("no field in %v", snap)
	}
	return found[1]
}

func (r *realTyping) view() vncKeys {
	r.t.Helper()
	srv := liveServer(r.t, r.e.h)
	ws, err := liveView(r.t, srv, r.owner, srv.URL, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = ws.Close() })
	keys := vncKeys{r.t, ws}
	keys.begin()
	return keys
}

func (r *realTyping) front(tab string) {
	r.t.Helper()
	acct, _ := testAccount(r.t.Context(), r.owner.id)
	if _, err := r.m.Do(r.t.Context(), acct, browser.Action{Op: browser.OpFront, Browser: browser.Personal, Tab: tab}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *realTyping) types(keys vncKeys, secret string) {
	r.t.Helper()
	for i := range len(secret) {
		keys.tap(secret[i])
		time.Sleep(40 * time.Millisecond)
	}
	for end := time.Now().Add(5 * time.Second); r.site.in("mine") != secret && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRealTypingUnderControlReachesNoOtherTab(t *testing.T) {
	r := newRealTyping(t)
	site := r.site
	tool := func(name string, args map[string]any) (map[string]any, error) { return r.tool(time.Minute, name, args) }
	other, mine := r.open("other"), r.open("mine")
	otherRef, mineRef := r.field(other), r.field(mine)
	r.open("restless")

	keys := r.view()
	ws := keys.ws
	if _, err := tool("browser_click", map[string]any{"tab": other, "ref": otherRef}); err != nil {
		t.Fatal(err)
	}
	clicked := time.Now()
	if _, err := tool("browser_click", map[string]any{"tab": mine, "ref": mineRef}); err != nil {
		t.Fatal(err)
	}
	tell(t, ws, controlMessage{Type: controlTake, ID: 1})
	hearsWithin(t, ws, controlMessage{Type: controlTaken, ID: 1}, 30*time.Second)
	t.Logf("control came %s after the click on the page that opens a window", time.Since(clicked).Round(time.Millisecond))
	r.front(mine)

	stop, stopped := make(chan struct{}), make(chan struct{})
	var tried, held int
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			tried++
			if _, err := tool("browser_click", map[string]any{"tab": other, "ref": otherRef}); refusalCode(err) == apierr.CodeBrowserUserInControl {
				held++
			}
		}
	}()
	secret := strings.Repeat("abcdefghij", 10)
	r.types(keys, secret)
	close(stop)
	<-stopped
	if site.in("mine") != secret || site.in("other") != "" {
		t.Errorf("typed %q: the person's tab got %q, the other tab %q", secret, site.in("mine"), site.in("other"))
	}
	if site.in("popup") != "" || site.opened("popup") != 1 {
		t.Errorf("the window opened by the page came %d times and got %q", site.opened("popup"), site.in("popup"))
	}
	if n := site.opened("unasked"); n != 0 {
		t.Errorf("a page nobody clicked opened %d windows", n)
	}
	if tried < 3 || held != tried {
		t.Errorf("%d of %d clicks were held", held, tried)
	}

	keys.key('z', true)
	tell(t, ws, controlMessage{Type: controlRelease})
	for end := time.Now().Add(5 * time.Second); ; {
		_, err := tool("browser_click", map[string]any{"tab": other, "ref": otherRef})
		if err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("after the browser was given back: %v", err)
		}
	}
	time.Sleep(1500 * time.Millisecond)
	_ = ws.Close()
	time.Sleep(1500 * time.Millisecond)
	if site.in("other") != "" {
		t.Errorf("a key still down when the browser was given back typed %q in the other tab", site.in("other"))
	}
}

func TestRealTypingUnderControlIsSafeFromAPageThatWakesLate(t *testing.T) {
	r := newRealTyping(t)
	late, mine := r.open("late"), r.open("mine")
	lateRef := r.field(late)
	keys := r.view()
	hung := false
	for try := 0; try < 10 && !hung; try++ {
		_, err := r.tool(2*time.Second, "browser_type", map[string]any{"tab": late, "ref": lateRef, "text": "x", "submit": true})
		hung = err != nil
	}
	if !hung {
		t.Fatal("the page answered every key before it hung")
	}
	gaveUp := time.Now()
	tell(t, keys.ws, controlMessage{Type: controlTake, ID: 1})
	hearsWithin(t, keys.ws, controlMessage{Type: controlTaken, ID: 1}, 40*time.Second)
	t.Logf("control came %s after the key was given up", time.Since(gaveUp).Round(time.Millisecond))
	r.front(mine)
	secret := strings.Repeat("abcdefghij", 18)
	r.types(keys, secret)
	if got := r.site.in("mine"); got != secret || r.site.in("popup") != "" {
		t.Errorf("typed %q: the person's tab got %q, the window opened late %q", secret, got, r.site.in("popup"))
	}
	if n := r.site.opened("popup"); n != 1 {
		t.Errorf("the page that woke late opened %d windows: the test needs one", n)
	}
}
