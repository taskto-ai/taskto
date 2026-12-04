//go:build unix

package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

type realSites struct {
	t    *testing.T
	http *httptest.Server
	tls  *httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func newRealSites(t *testing.T) *realSites {
	t.Helper()
	s := &realSites{t: t, hits: map[string]int{}}
	handler := http.HandlerFunc(s.serve)
	s.http = httptest.NewServer(handler)
	s.tls = httptest.NewTLSServer(handler)
	t.Cleanup(s.http.Close)
	t.Cleanup(s.tls.Close)
	return s
}

func (s *realSites) port(srv *httptest.Server) string {
	return strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
}

func (s *realSites) ports() []int {
	a, _ := strconv.Atoi(s.port(s.http))
	b, _ := strconv.Atoi(s.port(s.tls))
	return []int{a, b}
}

func (s *realSites) httpURL(path string) string { return "http://a.test:" + s.port(s.http) + path }

func (s *realSites) crossURL(path string) string { return "http://c.test:" + s.port(s.http) + path }

func (s *realSites) tlsURL(path string) string { return "https://s.test:" + s.port(s.tls) + path }

func (s *realSites) hit(tag string) {
	s.mu.Lock()
	s.hits[tag]++
	s.mu.Unlock()
}

func (s *realSites) count(tag string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[tag]
}

func (s *realSites) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.hits {
		n += c
	}
	return n
}

func (s *realSites) wait(tags ...string) {
	s.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for _, tag := range tags {
		for s.count(tag) == 0 {
			if time.Now().After(deadline) {
				s.t.Fatalf("the origin never saw %q (saw %v)", tag, s.snapshot())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func (s *realSites) snapshot() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]int{}
	for k, v := range s.hits {
		out[k] = v
	}
	return out
}

func (s *realSites) serve(w http.ResponseWriter, r *http.Request) {
	from := r.URL.Query().Get("from")
	html := func(body string) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<!doctype html><title>t</title>"+body)
	}
	switch r.URL.Path {
	case "/page":
		s.hit("page")
		html(`<iframe src="/frame?from=iframe-same"></iframe><iframe src="` + s.crossURL("/frame?from=iframe-cross") + `"></iframe>
<script>fetch('/data?from=page');new Worker('/worker.js');</script>`)
	case "/sw-page":
		s.hit("sw-page")
		html(`<script>navigator.serviceWorker.register('/sw.js').then(()=>navigator.serviceWorker.ready)
.then(()=>navigator.serviceWorker.controller?0:new Promise(r=>navigator.serviceWorker.addEventListener('controllerchange',r)))
.then(()=>fetch('/sw-dyn'));</script>`)
	case "/frame", "/popup", "/plain", "/startup", "/person":
		s.hit(strings.TrimPrefix(r.URL.Path, "/") + ":" + from)
		s.hit(from)
		html("ok")
	case "/worker.js":
		s.hit("worker-script")
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = io.WriteString(w, `fetch('/data?from=worker')`)
	case "/sw.js":
		s.hit("sw-script")
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = io.WriteString(w, `self.addEventListener('install',e=>self.skipWaiting());
self.addEventListener('activate',e=>e.waitUntil(clients.claim()));
self.addEventListener('fetch',e=>{const p=new URL(e.request.url).pathname;
if(p==='/sw-dyn')e.respondWith(fetch('/data?from=sw').then(r=>r.text()).then(t=>new Response(t)));
if(p==='/controlled')e.respondWith(fetch('/data?from=sw-cold').then(r=>r.text()).then(t=>new Response('<title>c</title>'+t,{headers:{'Content-Type':'text/html'}})));});`)
	case "/data":
		s.hit("data:" + from)
		s.hit(from)
		_, _ = io.WriteString(w, "data")
	default:
		s.hit("other:" + r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func testNames(_ context.Context, _, host string) ([]netip.Addr, error) {
	if strings.HasSuffix(host, ".test") {
		return mustAddrs("127.0.0.1"), nil
	}
	return nil, fmt.Errorf("no such host")
}

type realOptions struct {
	display  string
	profile  string
	startURL string
	secret   string
}

type realRun struct {
	t      *testing.T
	sites  *realSites
	cmd    *exec.Cmd
	c      *cdp
	g      *Guard
	f      *Filter
	exited chan struct{}
	opts   realOptions
}

func realChromium(t *testing.T) string {
	t.Helper()
	if os.Getenv("TASKTO_BROWSER_IT") != "1" {
		t.Skip("a real browser test: set TASKTO_BROWSER_IT=1 to run it")
	}
	bin := FindBins(os.Getenv("TASKTO_BROWSER_CHROMIUM"))[Chromium]
	if bin == "" {
		t.Fatal("TASKTO_BROWSER_IT=1 but Chromium is not installed")
	}
	return bin
}

func realXvfb(t *testing.T) string {
	t.Helper()
	realChromium(t)
	bin := FindBins("")[Xvfb]
	if bin == "" {
		t.Fatal("TASKTO_BROWSER_IT=1 but Xvfb is not installed")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-ac", "-displayfd", "3", "-nolisten", "tcp", "-screen", "0", "1280x800x24")
	cmd.ExtraFiles = []*os.File{w}
	NewGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	t.Cleanup(func() { _ = signalGroup(cmd.Process.Pid, sigKill); _ = cmd.Wait() })
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		t.Fatalf("Xvfb: %v", err)
	}
	return ":" + strings.TrimSpace(line)
}

func startReal(t *testing.T, s *realSites, o realOptions) *realRun {
	t.Helper()
	bin := realChromium(t)
	policy := egress.MustParse("127.0.0.1")
	f, err := StartFilter(FilterConfig{policy: &policy, resolve: testNames, ports: s.ports()})
	if err != nil {
		t.Fatal(err)
	}
	g := NewGuard(f)
	if o.secret != "" {
		g.secret = o.secret
	}
	if o.profile == "" {
		o.profile = t.TempDir()
	}
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	args := append([]string{
		"--user-data-dir=" + o.profile, "--remote-debugging-pipe", "--no-first-run", "--no-default-browser-check",
		"--password-store=basic", "--disable-dev-shm-usage", "--ignore-certificate-errors",
	}, f.ChromeFlags()...)
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + os.TempDir(), "LANG=C.UTF-8"}
	if os.Geteuid() == 0 {
		args = append(args, "--no-sandbox")
	}
	if o.display == "" {
		args = append(args, "--headless", "--window-size=1280,800")
	} else {
		args = append(args, "--window-position=0,0", "--window-size=1280,800")
		env = append(env, "DISPLAY="+o.display)
	}
	start := o.startURL
	if start == "" {
		start = "about:blank"
	}
	cmdR, cmdW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	cmd := exec.Command(bin, append(args, start)...)
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{cmdR, outW}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	NewGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = cmdR.Close()
	_ = outW.Close()
	r := &realRun{t: t, sites: s, cmd: cmd, g: g, f: f, exited: make(chan struct{}), opts: o}
	go func() { _ = cmd.Wait(); close(r.exited) }()
	r.c = g.Connect(cmdW, outR)
	t.Cleanup(r.stop)
	return r
}

func (r *realRun) install() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return r.g.Install(ctx)
}

func (r *realRun) autoAttachOnly() {
	r.t.Helper()
	if err := r.c.Call(context.Background(), "", "Target.setAutoAttach", autoAttachParams, nil); err != nil {
		r.t.Fatal(err)
	}
}

func (r *realRun) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = r.c.Call(ctx, "", "Browser.close", nil, nil)
	cancel()
	select {
	case <-r.exited:
	case <-time.After(5 * time.Second):
		_ = signalGroup(r.cmd.Process.Pid, sigKill)
		<-r.exited
	}
	_ = r.f.Close()
}

func (r *realRun) blank() (string, string) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		TargetID string `json:"targetId"`
	}
	if err := r.c.Call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &out); err != nil {
		r.t.Fatal(err)
	}
	session, err := r.g.waitSession(ctx, out.TargetID)
	if err != nil {
		r.t.Fatal(err)
	}
	return out.TargetID, session
}

func (r *realRun) navigate(session, url string) string {
	r.t.Helper()
	var out struct {
		ErrorText string `json:"errorText"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.c.Call(ctx, session, "Page.navigate", map[string]any{"url": url}, &out); err != nil {
		r.t.Fatal(err)
	}
	return out.ErrorText
}

func (r *realRun) eval(session, expr string) string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	err := r.c.Call(ctx, session, "Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true, "userGesture": true}, &out)
	if err != nil {
		r.t.Fatal(err)
	}
	if out.ExceptionDetails != nil {
		r.t.Fatalf("the probe threw: %s", out.ExceptionDetails)
	}
	var s string
	if json.Unmarshal(out.Result.Value, &s) != nil {
		return string(out.Result.Value)
	}
	return s
}

func (r *realRun) settled() {
	r.t.Helper()
	time.Sleep(1500 * time.Millisecond)
	if r.g.paused.Load() == 0 {
		r.t.Fatal("no request was ever paused: the guard saw nothing")
	}
	eventually(r.t, "no request left paused", func() bool { return r.g.Pending() == 0 })
	if err := r.g.Err(); err != nil {
		r.t.Fatalf("the guard failed: %v", err)
	}
}

func TestRealChromeAnswersTheProxyChallengeInEveryTab(t *testing.T) {
	realChromium(t)
	cold := []struct {
		name string
		tags []string
		run  func(r *realRun)
	}{
		{"a dedicated worker", []string{"data:cold-worker"}, func(r *realRun) {
			_, s := r.blank()
			r.eval(s, `new Worker(URL.createObjectURL(new Blob(["fetch('`+r.sites.httpURL("/data?from=cold-worker")+`',{mode:'no-cors'})"]))),1`)
		}},
		{"a pop-up opened with a URL", []string{"popup:cold-popup"}, func(r *realRun) {
			_, s := r.blank()
			r.eval(s, `window.open('`+r.sites.httpURL("/popup?from=cold-popup")+`'),1`)
		}},
		{"a cross-site frame", []string{"iframe-cross"}, func(r *realRun) {
			_, s := r.blank()
			r.eval(s, `var f=document.createElement('iframe');f.src='`+r.sites.crossURL("/frame?from=iframe-cross")+`';document.body.appendChild(f),1`)
		}},
		{"the agent's tab with frames, a worker and a service worker over https", []string{"page", "data:page", "iframe-same", "iframe-cross", "data:worker", "sw-script", "data:sw"}, func(r *realRun) {
			inst := newInstance(Personal, r.c)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if _, err := inst.open(ctx, r.sites.httpURL("/page")); err != nil {
				r.t.Fatal(err)
			}
			if _, err := inst.open(ctx, r.sites.tlsURL("/sw-page")); err != nil {
				r.t.Fatal(err)
			}
		}},
		{"a second tab", []string{"plain:second"}, func(r *realRun) {
			_, s := r.blank()
			r.navigate(s, r.sites.httpURL("/plain?from=first"))
			r.sites.wait("plain:first")
			_, s = r.blank()
			r.navigate(s, r.sites.httpURL("/plain?from=second"))
		}},
	}
	for _, tt := range cold {
		t.Run("cold: "+tt.name, func(t *testing.T) {
			s := newRealSites(t)
			r := startReal(t, s, realOptions{})
			r.autoAttachOnly()
			tt.run(r)
			s.wait(tt.tags...)
			r.settled()
		})
	}

	t.Run("warm: every kind, headless", func(t *testing.T) {
		s := newRealSites(t)
		r := startReal(t, s, realOptions{})
		if err := r.install(); err != nil {
			t.Fatal(err)
		}
		_, a := r.blank()
		r.navigate(a, s.httpURL("/page"))
		_, b := r.blank()
		r.eval(b, `window.open('`+s.httpURL("/popup?from=warm-popup")+`'),1`)
		r.eval(b, `var f=document.createElement('iframe');f.src='`+s.crossURL("/frame?from=warm-cross")+`';document.body.appendChild(f),1`)
		var created struct {
			TargetID string `json:"targetId"`
		}
		if err := r.c.Call(context.Background(), "", "Target.createTarget", map[string]any{"url": s.httpURL("/plain?from=created-with-url")}, &created); err != nil {
			t.Fatal(err)
		}
		_, c := r.blank()
		r.navigate(c, s.tlsURL("/sw-page"))
		s.wait("page", "data:page", "iframe-same", "iframe-cross", "data:worker", "popup:warm-popup", "warm-cross", "plain:created-with-url", "data:sw")
		r.settled()
		assertSecretIsInNoProcess(t, r)
	})

	t.Run("warm: a service worker started by the browser after a restart", func(t *testing.T) {
		s := newRealSites(t)
		profile := t.TempDir()
		first := startReal(t, s, realOptions{profile: profile})
		if err := first.install(); err != nil {
			t.Fatal(err)
		}
		_, a := first.blank()
		first.navigate(a, s.tlsURL("/sw-page"))
		s.wait("data:sw")
		first.settled()
		first.stop()

		second := startReal(t, s, realOptions{profile: profile})
		if err := second.install(); err != nil {
			t.Fatal(err)
		}
		_, b := second.blank()
		second.navigate(b, s.tlsURL("/controlled"))
		s.wait("data:sw-cold")
		second.settled()
	})

	t.Run("warm: the person's own window, headed", func(t *testing.T) {
		display := realXvfb(t)
		s := newRealSites(t)
		r := startReal(t, s, realOptions{display: display})
		if err := r.install(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		second := exec.Command(realChromium(t), "--user-data-dir="+r.opts.profile, s.httpURL("/person?from=person-window"))
		second.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "DISPLAY=" + display}
		if os.Geteuid() == 0 {
			second.Args = append(second.Args, "--no-sandbox")
		}
		_ = second.Run()
		s.wait("person-window")
		_, a := r.blank()
		r.navigate(a, s.httpURL("/page"))
		s.wait("data:worker", "iframe-cross")
		r.settled()
	})
}

func assertSecretIsInNoProcess(t *testing.T, r *realRun) {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Log("no /proc: the command lines and environments were not scanned")
		return
	}
	pgid := r.cmd.Process.Pid
	checked := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		rest := string(stat[strings.LastIndexByte(string(stat), ')')+2:])
		fields := strings.Fields(rest)
		if len(fields) < 3 || fields[2] != strconv.Itoa(pgid) {
			continue
		}
		read := 0
		for _, name := range []string{"cmdline", "environ"} {
			data, err := os.ReadFile(filepath.Join("/proc", e.Name(), name))
			if err != nil {
				continue
			}
			read++
			if strings.Contains(string(data), r.f.secret) {
				t.Errorf("the filter's secret is in /proc/%d/%s", pid, name)
			}
		}
		if read == 2 {
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no Chrome process was found in its group")
	}
}

func TestRealChromeSendsNothingButToTheFilter(t *testing.T) {
	realChromium(t)
	s := newRealSites(t)
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	var tcpAccepted atomic.Int64
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			tcpAccepted.Add(1)
			_ = c.Close()
		}
	}()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var udpPackets atomic.Int64
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := udp.ReadFrom(buf); err != nil {
				return
			}
			udpPackets.Add(1)
		}
	}()
	tcpPort := tcp.Addr().(*net.TCPAddr).Port
	udpPort := udp.LocalAddr().(*net.UDPAddr).Port

	r := startReal(t, s, realOptions{})
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	_, tab := r.blank()
	r.navigate(tab, s.httpURL("/plain?from=before"))
	s.wait("plain:before")

	probe := fmt.Sprintf(`(async()=>{const out=[];
for (const u of ['http://127.0.0.1:%[1]d/x','http://localhost:%[1]d/x','http://[::1]:%[1]d/x','https://127.0.0.1:%[1]d/x']) {
 try{await fetch(u,{mode:'no-cors'});out.push('reached')}catch(e){out.push('failed')}}
try{const ws=new WebSocket('ws://127.0.0.1:%[1]d/ws');await new Promise(res=>{ws.onerror=res;ws.onclose=res;setTimeout(res,2500)})}catch(e){}
const pc=new RTCPeerConnection({iceServers:[{urls:'stun:127.0.0.1:%[2]d'},{urls:'stun:localhost:%[2]d'}]});
pc.createDataChannel('x');await pc.setLocalDescription(await pc.createOffer());
await new Promise(res=>{pc.onicegatheringstatechange=()=>{if(pc.iceGatheringState==='complete')res()};setTimeout(res,4000)});
return out.join(',')})()`, tcpPort, udpPort)
	r.eval(tab, probe)
	if tcpAccepted.Load() != 0 || udpPackets.Load() != 0 {
		t.Fatalf("the listeners saw %d connections and %d packets while the filter was up", tcpAccepted.Load(), udpPackets.Load())
	}

	_ = r.f.Close()
	before := s.total()
	if got := r.eval(tab, `fetch('`+s.httpURL("/data?from=after-close")+`').then(()=>'reached',()=>'failed')`); got != "failed" {
		t.Fatalf("a fetch after the filter closed: %s", got)
	}
	if errText := r.navigate(tab, s.httpURL("/plain?from=after-close-nav")); errText == "" {
		t.Fatal("a navigation after the filter closed succeeded")
	}
	r.eval(tab, probe)
	time.Sleep(time.Second)
	if s.count("after-close") != 0 || s.count("plain:after-close-nav") != 0 || s.total() != before {
		t.Fatalf("an origin was reached after the filter closed: %v", s.snapshot())
	}
	if tcpAccepted.Load() != 0 || udpPackets.Load() != 0 {
		t.Fatalf("with the filter closed, the listeners saw %d connections and %d packets", tcpAccepted.Load(), udpPackets.Load())
	}
}

func TestRealChromeNothingRunsBeforeTheChallengeIsAnswered(t *testing.T) {
	realChromium(t)

	t.Run("a startup page that was started before the guard", func(t *testing.T) {
		s := newRealSites(t)
		r := startReal(t, s, realOptions{startURL: s.httpURL("/startup?from=startup")})
		time.Sleep(time.Second)
		if s.count("startup") != 0 {
			t.Fatal("a startup page reached its origin before any credentials were answered")
		}
		if err := r.install(); err != nil {
			t.Fatal(err)
		}
		r.settled()
	})

	t.Run("a wrong secret fails the start and leaves nothing running", func(t *testing.T) {
		s := newRealSites(t)
		r := startReal(t, s, realOptions{secret: "not-the-secret"})
		if err := r.install(); err == nil {
			t.Fatal("the start went ahead with a secret the filter does not accept")
		}
		select {
		case <-r.exited:
		case <-time.After(15 * time.Second):
			t.Fatal("Chrome kept running after a failed start")
		}
		if s.total() != 0 {
			t.Fatalf("an origin was reached: %v", s.snapshot())
		}
		if conn, err := net.DialTimeout("tcp", r.f.Addr(), time.Second); err == nil {
			_ = conn.Close()
			t.Fatal("the filter still listens")
		}
		if r.g.Pending() != 0 {
			t.Fatalf("%d requests left paused", r.g.Pending())
		}
	})

	t.Run("a close during setup leaves nothing running", func(t *testing.T) {
		s := newRealSites(t)
		r := startReal(t, s, realOptions{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := r.g.Install(ctx); err == nil {
			t.Fatal("a cancelled setup went ahead")
		}
		select {
		case <-r.exited:
		case <-time.After(15 * time.Second):
			t.Fatal("Chrome kept running after a cancelled setup")
		}
		if r.g.Pending() != 0 || s.total() != 0 {
			t.Fatalf("pending %d, origin hits %v", r.g.Pending(), s.snapshot())
		}
	})
}

func lanAddress() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && ipn.IP.IsGlobalUnicast() && !ipn.IP.IsLoopback() {
			return ipn.IP.String()
		}
	}
	return ""
}

func TestRealChromeSendsNoUDPAndNoLANTrafficDirect(t *testing.T) {
	realChromium(t)
	lan := lanAddress()
	if lan == "" {
		t.Skip("this machine has no address besides loopback to listen on")
	}
	s := newRealSites(t)
	tcp, err := net.Listen("tcp", lan+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	var tcpAccepted atomic.Int64
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			tcpAccepted.Add(1)
			_ = c.Close()
		}
	}()
	udp, err := net.ListenPacket("udp", lan+":0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	var udpPackets atomic.Int64
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := udp.ReadFrom(buf); err != nil {
				return
			}
			udpPackets.Add(1)
		}
	}()
	r := startReal(t, s, realOptions{})
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	_, tab := r.blank()
	r.navigate(tab, s.httpURL("/plain?from=lan-probe"))
	s.wait("plain:lan-probe")
	candidates := r.eval(tab, fmt.Sprintf(`(async()=>{const c=[];
const pc=new RTCPeerConnection({iceServers:[{urls:'stun:%s:%d'}]});
pc.onicecandidate=e=>{if(e.candidate)c.push(e.candidate.candidate)};
pc.createDataChannel('x');await pc.setLocalDescription(await pc.createOffer());
await new Promise(res=>{pc.onicegatheringstatechange=()=>{if(pc.iceGatheringState==='complete')res()};setTimeout(res,5000)});
try{await fetch('http://%s:%d/x',{mode:'no-cors'})}catch(e){}
return c.join('|')})()`, lan, udp.LocalAddr().(*net.UDPAddr).Port, lan, tcp.Addr().(*net.TCPAddr).Port))
	if strings.Contains(candidates, "typ host") || strings.Contains(candidates, "typ srflx") {
		t.Fatalf("WebRTC gathered candidates from the machine's own interfaces: %s", candidates)
	}
	time.Sleep(500 * time.Millisecond)
	if udpPackets.Load() != 0 || tcpAccepted.Load() != 0 {
		t.Fatalf("the machine's own address saw %d UDP packets and %d TCP connections from Chrome", udpPackets.Load(), tcpAccepted.Load())
	}
}

func TestRealSnapshotScriptRefusesANonWebPage(t *testing.T) {
	realChromium(t)
	s := newRealSites(t)
	r := startReal(t, s, realOptions{})
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	_, session := r.blank()
	if got := r.eval(session, snapshotJS); !strings.HasPrefix(got, "Title:") {
		t.Fatalf("about:blank: %q", got)
	}
	if text := r.navigate(session, "data:text/html,<title>kept</title><p>private</p>"); text != "" {
		t.Fatalf("the data page: %s", text)
	}
	if got := r.eval(session, snapshotJS); got != "" {
		t.Fatalf("a data: page was read: %q", got)
	}
	if text := r.navigate(session, s.httpURL("/plain?from=snapshot")); text != "" {
		t.Fatalf("the web page: %s", text)
	}
	if got := r.eval(session, snapshotJS); !strings.HasPrefix(got, "Title:") || !strings.Contains(got, "URL: http://a.test:") {
		t.Fatalf("a web page: %q", got)
	}
}
