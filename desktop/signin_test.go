package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const signInServer = "https://taskto.example.com"

type signInWorld struct {
	*browserSignIn
	pages  chan string
	opened chan string
}

func newSignInWorld(t *testing.T) *signInWorld { return signInWorldOf(t, &browserSignIn{}) }

func signInWorldOf(t *testing.T, signIn *browserSignIn) *signInWorld {
	t.Helper()
	w := &signInWorld{browserSignIn: signIn, pages: make(chan string, 10), opened: make(chan string, 10)}
	w.openPage = func(address string) error { w.pages <- address; return nil }
	w.openWindow = func(server, path string) error { w.opened <- server + " " + path; return nil }
	w.limit = time.Minute
	t.Cleanup(w.end)
	return w
}

func (w *signInWorld) started(t *testing.T, server string) url.Values {
	t.Helper()
	if err := w.begin(server); err != nil {
		t.Fatal(err)
	}
	page := <-w.pages
	fragment, found := strings.CutPrefix(page, server+"/desktop/sign-in#")
	asked, err := url.ParseQuery(fragment)
	if !found || err != nil || len(asked) != 3 {
		t.Fatalf("the browser was given %q", page)
	}
	return asked
}

type browsed struct {
	StatusCode int
	Header     http.Header
}

func browse(t *testing.T, port, method, target, host string) browsed {
	t.Helper()
	conn, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatalf("nothing waits any more: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\nContent-Length: 0\r\n\r\n", method, target, host)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return browsed{resp.StatusCode, resp.Header}
}

func silent(port string) func() bool {
	return func() bool {
		conn, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err == nil {
			_ = conn.Close()
		}
		return err != nil
	}
}

func (w *signInWorld) opensNothing(t *testing.T) {
	t.Helper()
	select {
	case got := <-w.opened:
		t.Fatalf("the window was sent to %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestASignInInTheBrowserEndsInTheWindow(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	w := newSignInWorld(t)
	asked, code := w.started(t, signInServer), newToken()
	port := asked.Get("port")
	if !isToken(asked.Get("state")) || !isToken(asked.Get("challenge")) {
		t.Fatalf("%v", asked)
	}
	resp := browse(t, port, "GET", "/signin?code="+code+"&state="+asked.Get("state"), "127.0.0.1:"+port)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != signInServer+"/desktop/done" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	verifier, found := strings.CutPrefix(<-w.opened, signInServer+" /desktop/exchange#code="+code+"&verifier=")
	sum := sha256.Sum256([]byte(verifier))
	if !found || !isToken(verifier) || base64.RawURLEncoding.EncodeToString(sum[:]) != asked.Get("challenge") {
		t.Fatal("the window did not get the code with the verifier of the challenge")
	}
	eventually(t, "it stopped listening", silent(port))
	if logged.Len() != 0 {
		t.Fatalf("something was logged: %q", logged.String())
	}
}

func TestARefusalInTheBrowserEndsTheSignIn(t *testing.T) {
	w := newSignInWorld(t)
	asked := w.started(t, signInServer)
	port := asked.Get("port")
	if resp := browse(t, port, "GET", "/signin?error=access_denied&state="+asked.Get("state"), "127.0.0.1:"+port); resp.StatusCode != http.StatusSeeOther {
		t.Fatal(resp.StatusCode)
	}
	eventually(t, "it stopped listening", silent(port))
	w.opensNothing(t)
}

func TestAnythingButTheOneAnswerIsRefusedAndTheWaitGoesOn(t *testing.T) {
	w := newSignInWorld(t)
	asked := w.started(t, signInServer)
	port, code := asked.Get("port"), newToken()
	host, right := "127.0.0.1:"+port, "code="+code+"&state="+asked.Get("state")
	for name, try := range map[string][3]string{
		"another state":     {"GET", "/signin?code=" + code + "&state=" + newToken(), host},
		"no state":          {"GET", "/signin?code=" + code, host},
		"two states":        {"GET", "/signin?" + right + "&state=" + asked.Get("state"), host},
		"an empty state":    {"GET", "/signin?code=" + code + "&state=", host},
		"another path":      {"GET", "/?" + right, host},
		"a longer path":     {"GET", "/signin/?" + right, host},
		"an escaped path":   {"GET", "/sign%69n?" + right, host},
		"another method":    {"POST", "/signin?" + right, host},
		"HEAD":              {"HEAD", "/signin?" + right, host},
		"another host":      {"GET", "/signin?" + right, "localhost:" + port},
		"a rebinding name":  {"GET", "/signin?" + right, "evil.example:" + port},
		"no port":           {"GET", "/signin?" + right, "127.0.0.1"},
		"a whole address":   {"GET", "http://" + host + "/signin?" + right, host},
		"an extra value":    {"GET", "/signin?" + right + "&next=x", host},
		"two codes":         {"GET", "/signin?" + right + "&code=" + code, host},
		"code and error":    {"GET", "/signin?" + right + "&error=access_denied", host},
		"another error":     {"GET", "/signin?error=server_error&state=" + asked.Get("state"), host},
		"a short code":      {"GET", "/signin?code=abc&state=" + asked.Get("state"), host},
		"a code with more":  {"GET", "/signin?code=" + code + "%26x&state=" + asked.Get("state"), host},
		"a broken query":    {"GET", "/signin?" + right + "&%zz", host},
		"nothing with them": {"GET", "/signin", host},
	} {
		if resp := browse(t, port, try[0], try[1], try[2]); resp.StatusCode != http.StatusNotFound || resp.Header.Get("Location") != "" {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	w.opensNothing(t)
	if resp := browse(t, port, "GET", "/signin?"+right, host); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("the right answer after the wrong ones: %d", resp.StatusCode)
	}
	<-w.opened
}

func TestOnlyOneAnswerIsTaken(t *testing.T) {
	w := newSignInWorld(t)
	asked := w.started(t, signInServer)
	w.mu.Lock()
	wait := w.now
	w.mu.Unlock()
	taken := 0
	for range 3 {
		request := httptest.NewRequest(http.MethodGet, "/signin?code="+newToken()+"&state="+asked.Get("state"), nil)
		request.Host = wait.host
		reply := httptest.NewRecorder()
		wait.http.Handler.ServeHTTP(reply, request)
		if reply.Code == http.StatusSeeOther {
			taken++
		}
	}
	<-w.opened
	w.opensNothing(t)
	if taken != 1 {
		t.Fatalf("%d answers were taken", taken)
	}
}

func TestASignInWaitsOnlyOnThisComputerAndOnAnOrdinaryPort(t *testing.T) {
	listener, err := listenHere()
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	at, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !at.IP.Equal(net.IPv4(127, 0, 0, 1)) || at.Port < 1024 {
		t.Fatalf("%v", listener.Addr())
	}
}

func TestASignInEnds(t *testing.T) {
	for name, end := range map[string]func(*signInWorld){
		"when it is ended":       func(w *signInWorld) { w.end() },
		"on a change of server":  func(w *signInWorld) { w.keepOnly("https://other.example.com") },
		"when another one began": func(w *signInWorld) { _ = w.begin(signInServer) },
	} {
		w := newSignInWorld(t)
		port := w.started(t, signInServer).Get("port")
		w.keepOnly(signInServer)
		if silent(port)() {
			t.Fatalf("%s: it ended before", name)
		}
		end(w)
		eventually(t, name, silent(port))
		w.opensNothing(t)
	}
}

func TestASignInEndsAfterItsTime(t *testing.T) {
	if signInLimit != 5*time.Minute {
		t.Fatal(signInLimit)
	}
	w := newSignInWorld(t)
	w.limit = 50 * time.Millisecond
	eventually(t, "the time ran out", silent(w.started(t, signInServer).Get("port")))
}

func TestABrowserThatDoesNotOpenLeavesNothingWaiting(t *testing.T) {
	w := newSignInWorld(t)
	w.openPage = func(address string) error { w.pages <- address; return errors.New("no browser") }
	if w.begin(signInServer) == nil {
		t.Fatal("it is not told")
	}
	_, port, _ := strings.Cut(<-w.pages, "&port=")
	eventually(t, "it stopped listening", silent(port))
}

func TestEverySignInHasSecretsOfItsOwn(t *testing.T) {
	w := newSignInWorld(t)
	one, two := w.started(t, signInServer), w.started(t, signInServer)
	if one.Get("state") == two.Get("state") || one.Get("challenge") == two.Get("challenge") || one.Get("state") == one.Get("challenge") {
		t.Fatal("two sign-ins share a value")
	}
}

func signInDesktop(t *testing.T) (*desktop, *signInWorld, func() string) {
	t.Helper()
	seen := filepath.Join(t.TempDir(), "seen")
	client := fakeClient(t, "window")
	t.Setenv(fakeSeen, seen)
	d := &desktop{client: client, panel: testPanel(t, client), tray: newTray(wordsIn(english))}
	w := signInWorldOf(t, &d.signIn)
	d.taskto = &tasktoWindow{program: os.Args[0], output: io.Discard}
	d.panel.openTaskto, d.panel.serverKept = d.openTaskto, d.signIn.keepOnly
	w.openWindow = d.taskto.openAt
	t.Cleanup(d.taskto.close)
	return d, w, func() string { data, _ := os.ReadFile(seen); return string(data) }
}

func TestTheAppsWindowIsSentToTheExchangePageThroughItsPipeOnly(t *testing.T) {
	d, w, seen := signInDesktop(t)
	if err := d.openTaskto(signInServer); err != nil {
		t.Fatal(err)
	}
	d.signInWithBrowser()
	_, asked, _ := strings.Cut(<-w.pages, "#")
	values, _ := url.ParseQuery(asked)
	port, code := values.Get("port"), newToken()
	browse(t, port, "GET", "/signin?code="+code+"&state="+values.Get("state"), "127.0.0.1:"+port)
	eventually(t, "the window got the order", func() bool { return strings.HasSuffix(seen(), "\nshow\n") })
	lines := strings.Split(seen(), "\n")
	if lines[0] != "-window "+signInServer || !strings.HasPrefix(lines[1], "open /desktop/exchange#code="+code+"&verifier=") || strings.Count(seen(), code) != 1 {
		t.Fatalf("%q", lines)
	}
	if shown := fmt.Sprintf("%+v", d.panel.Overview()); strings.Contains(shown, code) {
		t.Fatal("the panel shows the code")
	}
}

func TestTheAppEndsASignInWithItsServerItsWindowAndItself(t *testing.T) {
	for name, end := range map[string]func(*desktop){
		"the saved server changed":  func(d *desktop) { _ = d.panel.SetServer("https://other.example.com") },
		"another server was opened": func(d *desktop) { _ = d.openTaskto("https://other.example.com") },
		"the app quit":              func(d *desktop) { d.shutdown() },
		"the window was closed":     func(d *desktop) { d.tasktoGone(false) },
	} {
		t.Run(name, func(t *testing.T) {
			d, w, _ := signInDesktop(t)
			if err := d.openTaskto(signInServer); err != nil {
				t.Fatal(err)
			}
			d.signInWithBrowser()
			_, port, _ := strings.Cut(<-w.pages, "&port=")
			if silent(port)() {
				t.Fatal("it does not wait")
			}
			end(d)
			eventually(t, name, silent(port))
		})
	}
}

func TestWithNoWindowNoSignInBegins(t *testing.T) {
	d, w, _ := signInDesktop(t)
	d.signInWithBrowser()
	if len(w.pages) != 0 {
		t.Fatal("the browser was opened")
	}
}

func TestTheWindowOpensPathsOfItsOwnServerOnly(t *testing.T) {
	policy := windowPolicy{signInServer}
	var opened []string
	order := policy.opens(func(address string) { opened = append(opened, address) })
	orders := []string{
		"open /desktop/exchange#code=a&verifier=b", "open /", "open ", "open", "open https://evil.example/", "open //evil.example/", `open /\evil.example/`, `open \\evil.example`,
		"open @evil.example/", "open .evil.example/", "open :8443/", "open javascript:alert(1)", "open /a b", "open /a\tb", "open /\u00e9", "open  /x", "Open /x", "open /" + strings.Repeat("x", longestPath),
		"show",
	}
	shows, ends := 0, 0
	followOrders(strings.NewReader(strings.Join(orders, "\n")), func() { shows++ }, order, func(string) {}, func() { ends++ })
	if want := []string{signInServer + "/desktop/exchange#code=a&verifier=b", signInServer + "/"}; !slices.Equal(opened, want) || shows != 1 || ends != 1 {
		t.Fatalf("%q %d %d", opened, shows, ends)
	}
}

func TestTheAppSendsAPathToTheWindowOfThatServerOnly(t *testing.T) {
	d, _, seen := signInDesktop(t)
	if d.taskto.openAt(signInServer, "/x") == nil {
		t.Fatal("a window that isn't there took an order")
	}
	if err := d.openTaskto(signInServer); err != nil {
		t.Fatal(err)
	}
	for server, path := range map[string]string{"https://other.example.com": "/x", signInServer: "/x\nend"} {
		if d.taskto.openAt(server, path) == nil {
			t.Errorf("%s %q was sent", server, path)
		}
	}
	d.taskto.close()
	if strings.Contains(seen(), "open") {
		t.Fatalf("%q", seen())
	}
}

func TestOnlyAServerThatOffersItGetsTheControl(t *testing.T) {
	for name, c := range map[string]struct {
		status            int
		kind, body        string
		offered, answered bool
	}{
		"offers":         {200, "application/json", `{"password":true,"sso":[],"desktop_sign_in":true}`, true, true},
		"says no":        {200, "application/json", `{"password":true,"sso":[],"desktop_sign_in":false}`, false, true},
		"older":          {200, "application/json; charset=utf-8", `{"password":true,"sso":[]}`, false, true},
		"another shape":  {200, "application/json", `{"password":true,"desktop_sign_in":"yes"}`, false, false},
		"something else": {200, "application/json", `{"desktop_sign_in":true}`, false, false},
		"a page":         {200, "text/html", `{"password":true,"desktop_sign_in":true}`, false, false},
		"an error":       {502, "application/json", `{"password":true,"desktop_sign_in":true}`, false, false},
		"a redirect":     {302, "application/json", `{"password":true,"desktop_sign_in":true}`, false, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/login/methods" || r.Header.Get("Cookie") != "" {
				t.Errorf("%s: asked %s %s", name, r.Method, r.URL)
			}
			w.Header().Set("Content-Type", c.kind)
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		if offered, answered := offersBrowserSignIn(t.Context(), server.URL); offered != c.offered || answered != c.answered {
			t.Errorf("%s: %v %v", name, offered, answered)
		}
		server.Close()
	}
}

func TestTheControlWaitsForAServerThatIsAwayAndIsOfferedOnce(t *testing.T) {
	for _, offers := range []bool{true, false} {
		asked, offered := 0, 0
		offerWhenAnswered(t.Context(), time.Millisecond, func(context.Context) (bool, bool) {
			asked++
			return offers && asked == 3, asked == 3
		}, func() { offered++ })
		if asked != 3 || (offered == 1) != offers || offered > 1 {
			t.Errorf("%v: asked %d, offered %d", offers, asked, offered)
		}
	}
}
