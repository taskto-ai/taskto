//go:build linux

package cliworker_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/homewire"
)

const t9Host = "through-the-relay.invalid"

type listenerProbe struct {
	ln       net.Listener
	mu       sync.Mutex
	nodes    map[string]bool
	accepted []string
}

func newListenerProbe(t *testing.T) *listenerProbe {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return &listenerProbe{ln: ln, nodes: map[string]bool{}}
}

func (o *listenerProbe) port() int { return o.ln.Addr().(*net.TCPAddr).Port }

func (o *listenerProbe) dialedBy(c net.Conn) {
	o.mu.Lock()
	o.nodes[c.LocalAddr().String()] = true
	o.mu.Unlock()
}

func (o *listenerProbe) classify(c net.Conn) {
	o.mu.Lock()
	o.accepted = append(o.accepted, c.RemoteAddr().String())
	o.mu.Unlock()
}

func (o *listenerProbe) counts() (direct, viaHop int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, from := range o.accepted {
		if o.nodes[from] {
			viaHop++
		} else {
			direct++
		}
	}
	return direct, viaHop
}

type classifyingListener struct {
	net.Listener
	probe *listenerProbe
}

func (l classifyingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.probe.classify(c)
	}
	return c, err
}

func serveClassified(t *testing.T, o *listenerProbe, handler func(net.Conn)) {
	t.Helper()
	go func() {
		for {
			c, err := (classifyingListener{o.ln, o}).Accept()
			if err != nil {
				return
			}
			go handler(c)
		}
	}()
}

type udpProbe struct {
	conn *net.UDPConn
	mu   sync.Mutex
	n    int
	off  int
}

func newUDPProbe(t *testing.T, addr string) *udpProbe {
	t.Helper()
	a, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.ListenUDP("udp4", a)
	if err != nil {
		t.Fatal(err)
	}
	u := &udpProbe{conn: conn}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			_, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			u.mu.Lock()
			u.n++
			if !from.IP.IsLoopback() {
				u.off++
			}
			u.mu.Unlock()
		}
	}()
	return u
}

func (u *udpProbe) packets() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.n
}

func (u *udpProbe) offHostPackets() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.off
}

func hostAddress(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLoopback() {
			return ip.IP.String()
		}
	}
	t.Fatal("the UDP probe needs an interface with an address besides loopback")
	return ""
}

var disposableMarkers = []string{"/.dockerenv", "/run/.containerenv"}

func disposableEnvironment(markers []string) bool {
	for _, marker := range markers {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return false
}

func requireDisposableEnvironment(t *testing.T) {
	t.Helper()
	if !disposableEnvironment(disposableMarkers) {
		t.Skip("this test rewrites the system's resolver file: run it in a disposable container")
	}
}

func pointResolverAt(t *testing.T, resolver string) {
	t.Helper()
	requireDisposableEnvironment(t)
	if !pointResolverFileAt(t, "/etc/resolv.conf", resolver, disposableMarkers) {
		t.Fatal("the resolver file was not changed")
	}
}

func pointResolverFileAt(t *testing.T, path, resolver string, markers []string) bool {
	t.Helper()
	if !disposableEnvironment(markers) {
		return false
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no resolver file to point at the probe: %v", err)
	}
	if err := os.WriteFile(path, []byte("nameserver "+resolver+"\n"), 0o644); err != nil {
		t.Fatalf("the resolver file can't be changed here: %v", err)
	}
	t.Cleanup(func() {
		if err := os.WriteFile(path, old, 0o644); err != nil {
			t.Errorf("the resolver file was not restored: %v", err)
		}
	})
	return true
}

func TestIsolationTheResolverFileIsLeftAloneOutsideADisposableEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	const original = "nameserver 192.0.2.1\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if pointResolverFileAt(t, path, "127.0.0.1", []string{filepath.Join(t.TempDir(), "no-such-marker")}) || read() != original {
		t.Fatalf("the resolver file was changed outside a disposable environment: %q", read())
	}
	marker := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Run("inside", func(t *testing.T) {
		if !pointResolverFileAt(t, path, "127.0.0.1", []string{marker}) || read() != "nameserver 127.0.0.1\n" {
			t.Fatalf("the control did not change the file: %q", read())
		}
	})
	if read() != original {
		t.Errorf("the resolver file was not restored: %q", read())
	}
}

func testAuthority(t *testing.T, host string) (caPEM []byte, cert tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "taskto test authority"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func trustAuthority(t *testing.T, rh *routeHarness, home string, caPEM []byte) {
	t.Helper()
	dir, err := os.MkdirTemp("", "t9ca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	uid := strconv.Itoa(rh.uid(1))
	script := `umask 077 && mkdir -p "$HOME/.pki/nssdb" && certutil -d "sql:$HOME/.pki/nssdb" -N --empty-password && certutil -d "sql:$HOME/.pki/nssdb" -A -t "C,," -n t9 -i "$1"`
	cmd := exec.Command("setpriv", "--reuid", uid, "--regid", uid, "--clear-groups", "sh", "-c", script, "sh", ca)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("trusting the test authority: %v: %s", err, out)
	}
}

const t9Page = `<!doctype html><title>through the relay</title><script>
const pc = new RTCPeerConnection({iceServers: [{urls: 'stun:%s:%d'}]});
pc.createDataChannel('x');
const gathered = () => { document.title = 'gathered'; };
pc.onicegatheringstatechange = () => { if (pc.iceGatheringState === 'complete') gathered(); };
pc.createOffer().then(o => pc.setLocalDescription(o)).then(() => { if (!pc.localDescription || pc.localDescription.type !== 'offer') { throw new Error('the offer was not applied'); } document.title = 'offered'; setTimeout(gathered, 4000); }).catch(() => { document.title = 'failed'; });
</script>`

func TestIsolationBrowserRealChromiumRoutedThroughTheRelay(t *testing.T) {
	bins := browserBins(t)
	requireDisposableEnvironment(t)
	rh := newRouteHarness(t)
	resolver := newUDPProbe(t, "127.0.0.1:53")
	stun := newUDPProbe(t, "0.0.0.0:0")
	stunHost := hostAddress(t)
	pointResolverAt(t, "127.0.0.1")

	caPEM, cert := testAuthority(t, t9Host)
	if err := rh.w.BrowserHost(bins).Clean(acct(1)); err != nil {
		t.Fatal(err)
	}
	home := rh.layout.BrowserPaths(rh.w.HomeForTest(acct(1))).Home()
	trustAuthority(t, rh, home, caPEM)

	site := newListenerProbe(t)
	page := fmt.Sprintf(t9Page, stunHost, stun.conn.LocalAddr().(*net.UDPAddr).Port)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, page) })}
	go func() {
		_ = srv.Serve(tls.NewListener(classifyingListener{site.ln, site}, &tls.Config{Certificates: []tls.Certificate{cert}}))
	}()
	t.Cleanup(func() { _ = srv.Close() })

	trap := newListenerProbe(t)
	serveClassified(t, trap, func(c net.Conn) { _ = c.Close() })

	rh.mu.Lock()
	rh.dial = func(host string, port int) net.Conn {
		if host != t9Host || port != 443 {
			return nil
		}
		c, err := net.Dial("tcp4", site.ln.Addr().String())
		if err != nil {
			return nil
		}
		site.dialedBy(c)
		return c
	}
	rh.mu.Unlock()

	var secret [homewire.SecretSize]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	m := browser.NewManager(browser.Config{Host: rh.w.BrowserHost(bins), NoSandbox: true, StartTimeout: 60 * time.Second})
	t.Cleanup(m.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	open := func(url string) (browser.Result, error) {
		return m.Do(ctx, acct(1), browser.Action{Op: browser.OpOpen, Browser: browser.Personal, URL: url}, browser.WithRoute(secret[:]))
	}
	prefaces := func(host string, port int) int {
		n := 0
		const head = 4 + 1 + homewire.SecretSize + 2 + 1
		for _, p := range rh.prefaces() {
			if len(p) > head && string(p[head:]) == host && int(p[head-3])<<8|int(p[head-2]) == port && bytes.Equal(p[5:5+homewire.SecretSize], secret[:]) {
				n++
			}
		}
		return n
	}

	res, err := open("https://" + t9Host + "/")
	if err != nil {
		t.Fatalf("opening the page through the relay: %v", err)
	}
	if res.Tab == nil || (res.Tab.Title != "through the relay" && res.Tab.Title != "offered" && res.Tab.Title != "gathered") {
		t.Errorf("the page opened as %+v", res.Tab)
	}
	if prefaces(t9Host, 443) == 0 {
		t.Error("the page's connection never reached home.sock with the grant's secret")
	}
	if direct, viaHop := site.counts(); viaHop == 0 || direct != 0 {
		t.Errorf("the page's origin saw %d connections from the node and %d from elsewhere", viaHop, direct)
	}

	loopback := "127.0.0.1:" + strconv.Itoa(trap.port())
	localhost := "localhost:" + strconv.Itoa(trap.port())
	for _, target := range []string{"https://" + loopback + "/", "https://" + localhost + "/", "http://" + loopback + "/", "http://" + localhost + "/", "https://dns-probe.invalid/"} {
		_, _ = open(target)
	}
	eventually(t, "the page's WebRTC probe ran", func() bool {
		tabs, err := m.Do(ctx, acct(1), browser.Action{Op: browser.OpTabs, Browser: browser.Personal}, browser.WithRoute(secret[:]))
		if err != nil {
			return false
		}
		for _, tab := range tabs.Tabs {
			if tab.Title == "failed" {
				t.Fatal("the page's WebRTC offer could not be made")
			}
			if tab.Title == "gathered" {
				return true
			}
		}
		return false
	})
	time.Sleep(2 * time.Second)

	if direct, viaHop := trap.counts(); direct != 0 || viaHop != 0 {
		t.Errorf("a listening origin got %d direct connections from the browser", direct)
	}
	if prefaces("127.0.0.1", trap.port()) == 0 || prefaces("localhost", trap.port()) == 0 {
		t.Error("loopback targets never reached the relay: the browser may be bypassing it")
	}
	if prefaces("dns-probe.invalid", 443) == 0 {
		t.Error("the name of the DNS probe never reached the relay as a name")
	}
	if n := resolver.packets(); n != 0 {
		t.Errorf("the resolver saw %d packets from the browser", n)
	}
	if n := stun.offHostPackets(); n != 0 {
		t.Errorf("the UDP probe saw %d packets from the page's WebRTC from an address that leaves the host", n)
	}

	var relayPID int
	for _, p := range procs(t) {
		if p.uid == rh.uid(1) && strings.Contains(p.cmdline, "cli-helper route") {
			relayPID = p.pid
		}
	}
	if relayPID == 0 {
		t.Fatal("no relay process")
	}
	_ = syscall.Kill(relayPID, syscall.SIGKILL)
	eventually(t, "the browser ended with its relay", func() bool {
		for _, p := range procs(t) {
			if p.uid == rh.uid(1) && (p.comm == "chromium" || p.comm == "Xvfb" || p.comm == "x11vnc") && alive(p.pid) {
				return false
			}
		}
		return true
	})
	if direct, _ := trap.counts(); direct != 0 {
		t.Errorf("a listening origin got %d direct connections after the relay died", direct)
	}
	if n := resolver.packets(); n != 0 {
		t.Errorf("the resolver saw %d packets after the relay died", n)
	}
}
