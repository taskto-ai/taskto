package nodes

import (
	"context"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

func rawSend(t *testing.T, fd int, data []byte) {
	t.Helper()
	if err := sendBytes(fd, data, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func frameBytes(kind byte, id uint32, payload []byte) []byte {
	return append(rawHeader(kind, id, uint32(len(payload)&math.MaxInt32)), payload...)
}

func sendFromAChild(t *testing.T, fd int, text string) {
	t.Helper()
	dup, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		t.Fatal(err)
	}
	end := os.NewFile(uintptr(dup), "link end")
	cmd := exec.Command("/bin/sh", "-c", "printf '%s' '"+text+"' >&3")
	cmd.ExtraFiles = []*os.File{end}
	runErr := cmd.Run()
	_ = end.Close()
	if runErr != nil {
		t.Fatal(runErr)
	}
}

func sendRights(t *testing.T, fd int, data []byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	if err := unix.Sendmsg(fd, data, unix.UnixRights(int(w.Fd())), nil, unix.MSG_NOSIGNAL); err != nil {
		t.Fatal(err)
	}
}

func credentialedPair(t *testing.T) (*peerConn, *peerConn) {
	t.Helper()
	pid, uid, gid := unprivilegedPeer(t)
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range pair {
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
			t.Fatal(err)
		}
	}
	gate, err := newPeerConn(os.NewFile(uintptr(pair[0]), "gate end"), pid, uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	node, err := newPeerConn(os.NewFile(uintptr(pair[1]), "node end"), pid, uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gate.Close(); _ = node.Close() })
	return gate, node
}

func TestFramesCrossARealCredentialedLinkInBothDirectionsAndAnotherTunnelFollows(t *testing.T) {
	gatePeer, nodePeer := credentialedPair(t)
	counter, _ := counterHandler()
	nodeEnded := make(chan error, 1)
	go func() { nodeEnded <- serveNodeWithPinHook(nodePeer, nil, linkLimits{}, counter) }()
	r := newGateRig(t, time.Hour, linkLimits{})
	r.peer = gatePeer
	first := r.offer()
	r.start()
	for i, tunnel := range []net.Conn{first, nil} {
		if i == 1 {
			tunnel = r.offer()
		}
		cc := h2Client(t, tunnel)
		if status, body := get(t, cc, "/n"); status != 200 || body != string(rune('1'+i)) {
			t.Fatalf("tunnel %d: %d %q", i+1, status, body)
		}
		_ = tunnel.Close()
	}
	select {
	case err := <-nodeEnded:
		t.Fatalf("the node ended: %v", err)
	case err := <-r.ended:
		t.Fatalf("the gate ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAFramesBodyFromAnotherProcessEndsTheNodesLinkAndNothingOfTheFrameIsApplied(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	conn, fd := peerPair(t, pid, uid, gid)
	var served atomic.Int32
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served.Add(1) })
	ended := make(chan error, 1)
	go func() { ended <- serveNodeTunnels(t.Context(), conn, handler, nil, linkLimits{}) }()
	rawSend(t, fd, frameBytes(frameOpen, 1, nil))
	rawSend(t, fd, rawHeader(frameData, 1, 3))
	sendFromAChild(t, fd, "abc")
	select {
	case err := <-ended:
		if err == nil || !strings.Contains(err.Error(), "peer identity mismatch") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the node kept a link that carried a frame from another process")
	}
	if served.Load() != 0 {
		t.Fatal("the frame was applied")
	}
}

func TestAFramesBodyFromAnotherProcessEndsTheGatesLinkAndTheTunnelGetsNothing(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	conn, fd := peerPair(t, pid, uid, gid)
	link := newGateLink(conn, time.Hour, linkLimits{})
	near, far := net.Pipe()
	t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
	if _, err := link.open(near); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- link.readLoop() }()
	rawSend(t, fd, rawHeader(frameData, 1, 3))
	sendFromAChild(t, fd, "abc")
	select {
	case err := <-ended:
		if err == nil || !strings.Contains(err.Error(), "peer identity mismatch") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the gate kept a link that carried a frame from another process")
	}
	_ = far.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, _ := far.Read(make([]byte, 8)); n != 0 {
		t.Fatalf("%d bytes of the frame reached the tunnel", n)
	}
}

func TestAFramesBodyCarryingARightEndsBothLinks(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	t.Run("node", func(t *testing.T) {
		conn, fd := peerPair(t, pid, uid, gid)
		ended := make(chan error, 1)
		counter, _ := counterHandler()
		go func() { ended <- serveNodeTunnels(t.Context(), conn, counter, nil, linkLimits{}) }()
		rawSend(t, fd, frameBytes(frameOpen, 1, nil))
		rawSend(t, fd, rawHeader(frameData, 1, 3))
		sendRights(t, fd, []byte("abc"))
		select {
		case err := <-ended:
			if err == nil || !strings.Contains(err.Error(), "invalid peer message") {
				t.Fatalf("got %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the node kept the link")
		}
	})
	t.Run("gate", func(t *testing.T) {
		conn, fd := peerPair(t, pid, uid, gid)
		link := newGateLink(conn, time.Hour, linkLimits{})
		near, far := net.Pipe()
		t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
		if _, err := link.open(near); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- link.readLoop() }()
		rawSend(t, fd, rawHeader(frameData, 1, 3))
		sendRights(t, fd, []byte("abc"))
		select {
		case err := <-ended:
			if err == nil || !strings.Contains(err.Error(), "invalid peer message") {
				t.Fatalf("got %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the gate kept the link")
		}
	})
}

func TestEachOfPidUidAndGidIsCheckedOnEveryFrameOfBothLinks(t *testing.T) {
	pid, uid, gid := unprivilegedPeer(t)
	type identity struct {
		pid      int32
		uid, gid uint32
	}
	for name, expect := range map[string]identity{
		"pid": {pid + 1, uid, gid},
		"uid": {pid, uid + 1, gid},
		"gid": {pid, uid, gid + 1},
	} {
		t.Run(name+" on the node", func(t *testing.T) {
			conn, fd := peerPair(t, expect.pid, expect.uid, expect.gid)
			counter, _ := counterHandler()
			ended := make(chan error, 1)
			go func() { ended <- serveNodeTunnels(t.Context(), conn, counter, nil, linkLimits{}) }()
			rawSend(t, fd, frameBytes(frameOpen, 1, nil))
			select {
			case err := <-ended:
				if err == nil || !strings.Contains(err.Error(), "peer identity mismatch") {
					t.Fatalf("got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the node accepted a frame from another identity")
			}
		})
		t.Run(name+" on the gate", func(t *testing.T) {
			conn, fd := peerPair(t, expect.pid, expect.uid, expect.gid)
			link := newGateLink(conn, time.Hour, linkLimits{})
			near, far := net.Pipe()
			t.Cleanup(func() { _ = near.Close(); _ = far.Close() })
			if _, err := link.open(near); err != nil {
				t.Fatal(err)
			}
			ended := make(chan error, 1)
			go func() { ended <- link.readLoop() }()
			rawSend(t, fd, frameBytes(frameData, 1, []byte("abc")))
			select {
			case err := <-ended:
				if err == nil || !strings.Contains(err.Error(), "peer identity mismatch") {
					t.Fatalf("got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the gate accepted a frame from another identity")
			}
		})
	}
}

type blockingBrowsers struct {
	countedBrowsers
	entered chan struct{}
	left    chan struct{}
}

func (b *blockingBrowsers) Status(ctx context.Context, account cliowner.Account) (map[browser.Kind]browser.State, error) {
	b.calls.Add(1)
	close(b.entered)
	<-ctx.Done()
	close(b.left)
	return nil, ctx.Err()
}

func TestTheNodeEntryKeepsItsStateAcrossTunnelsAndStopsItsBrowsersOnlyWhenTheLinkEnds(t *testing.T) {
	blocking := &blockingBrowsers{countedBrowsers: countedBrowsers{personal: true, testing: true}, entered: make(chan struct{}), left: make(chan struct{})}
	probe := &factoryProbe{}
	var hooked atomic.Int32
	opts := NodeOptions{
		Account:  cliowner.Account{User: 7, Identity: nodeTestIdentity},
		Browsers: probe.factory(blocking),
		Display:  func() ([]string, error) { return nil, nil },
		Link:     func(*NodeLink) { hooked.Add(1) },
	}
	gate, node := tcpPair(t)
	h := newGateHarness(t, gate)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- opts.serve(ctx, node) }()
	paired := func(cc *http.ClientConn, path string) (int, string) {
		reqCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://node"+path, nil)
		req.Header.Set(IdentityHeader, nodeTestIdentity)
		resp, err := cc.RoundTrip(req)
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	first := h.tunnel(1)
	cc := h2Client(t, first)
	go func() { _, _ = paired(cc, "/browser/users/7") }()
	<-blocking.entered
	_ = first.Close()
	select {
	case <-blocking.left:
	case <-time.After(5 * time.Second):
		t.Fatal("a request blocked in the worker kept running after its tunnel ended")
	}
	if probe.stopped.Load() != 0 {
		t.Fatal("the browsers were stopped when a tunnel ended")
	}
	second := h.tunnel(2)
	cc2 := h2Client(t, second)
	if status, _ := paired(cc2, "/health"); status != http.StatusOK {
		t.Fatalf("health on the second tunnel: %d", status)
	}
	other := map[string]string{"X-Taskto-Identity": strings.Repeat("a", 32)}
	reqCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://node/health", nil)
	for k, v := range other {
		req.Header.Set(k, v)
	}
	resp, err := cc2.RoundTrip(req)
	stop()
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("another identity on the second tunnel: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	if probe.built.Load() != 1 || hooked.Load() != 1 {
		t.Fatalf("the factory ran %d times and the link hook %d times", probe.built.Load(), hooked.Load())
	}
	cancel()
	select {
	case err := <-ended:
		_ = err
	case <-time.After(5 * time.Second):
		t.Fatal("the node kept serving")
	}
	if probe.stopped.Load() != 1 {
		t.Fatalf("the browsers were stopped %d times at the link's end", probe.stopped.Load())
	}
}
