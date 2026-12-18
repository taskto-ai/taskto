package nodes

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/winsec"
)

func windowsState(t *testing.T) *windowsGate {
	t.Helper()
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var path [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &path[0], uint32(len(path)), 0)
	if err != nil {
		t.Fatal(err)
	}
	g := &windowsGate{dir: strings.TrimPrefix(windows.UTF16ToString(path[:n]), `\\?\`) + `\gate`, policy: winsec.Private{Owner: owner, Gate: true}}
	if err := g.policy.EnsureDir(g.dir); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestWindowsGatePairing(t *testing.T) {
	g := windowsState(t)
	if _, err := openWindowsGate(nil); err == nil {
		t.Fatal("allowed unverified gate")
	}
	if _, state := g.load(); state != recordUnpaired {
		t.Fatal(state)
	}
	unlock, err := g.lock()
	if err != nil {
		t.Fatal(err)
	}
	_, state := g.load()
	unlock()
	if state != recordBusy {
		t.Fatal("failed to serialize", state)
	}
	var hits atomic.Int32
	body := pairReplyBody(t, 7, testCredential(), "amber moon river")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	req := testPairRequest()
	req.Server = srv.URL
	data, err := encodePairRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var in, out bytes.Buffer
	for _, p := range [][]byte{[]byte("invalid"), data, data} {
		if err := writePairFrame(&in, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.servePair(t.Context(), &in, &out); !errors.Is(err, errPairRequest) {
		t.Fatal(err)
	}
	if hits.Load() != 1 || strings.Contains(out.String(), testCredential()) {
		t.Fatal("credential leaked or re-paired")
	}
	for i, want := range []pairStatus{pairFailed, pairPaired, pairAlreadyPaired} {
		var seq uint64
		if err := binary.Read(&out, binary.BigEndian, &seq); err != nil || seq != uint64(i+1) {
			t.Fatal(seq, err)
		}
		status, phrase, err := readPairReply(&out)
		if err != nil || status != want || (status == pairPaired) != (phrase == "amber moon river") {
			t.Fatal(status, err)
		}
	}
	if out.Len() != 0 {
		t.Fatal("unexpected reply bytes")
	}
	got, state := g.load()
	if state != recordPaired || got.server != srv.URL || got.account != testAccount || got.credential != testCredential() {
		t.Fatal("invalid credential state")
	}
	second := got
	second.server = "https://another.example"
	if g.write(second.encode()) == nil {
		t.Fatal("overwritten")
	}
	if record, state := g.load(); state != recordPaired || record != got {
		t.Fatal("record changed")
	}
	if err := os.Link(g.dir+`\credential`, g.dir+`\second`); err != nil {
		t.Fatal(err)
	}
	if _, state := g.load(); state != recordUnknown {
		t.Fatal("accepted linked credential")
	}
}

func TestWindowsGateReconnectAndStop(t *testing.T) {
	server := newFakeServer(t, false)
	server.dropFirst = 1
	g := windowsState(t)
	if err := g.write(server.record0().encode()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	peer, node := net.Pipe()
	defer node.Close()
	request, write := io.Pipe()
	defer write.Close()
	read, reply := io.Pipe()
	defer read.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- g.serve(ctx, peer, request, reply) }()
	nodeEnd := make(chan error, 1)
	s := testWindowsSession(t)
	go func() { nodeEnd <- s.serve(ctx, node, "unknown") }()
	for range 2 {
		probe := server.waitProbe()
		if probe.err != nil || probe.status != http.StatusOK || bytes.Contains(probe.body, []byte(server.credential)) {
			t.Fatal("probe", probe.err, probe.status)
		}
		var health cliworker.NodeHealth
		if json.Unmarshal(probe.body, &health) != nil || !parseHealth(probe.body) || health.Previous != "unknown" || health.Boot != processBoot || len(health.CLIs) != 0 || health.AllowUnprompted {
			t.Fatal("invalid node health")
		}
	}
	cancel()
	for _, done := range []chan error{stopped, nodeEnd} {
		select {
		case err := <-done:
			if err == nil && done == stopped {
				t.Fatal("gate lost stop reason")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("failed to stop")
		}
	}
	log := windowsLog(t, s, "session.log")
	if !strings.Contains(log, " started\n") || !strings.HasSuffix(log, " ended\n") || strings.Contains(log, server.credential) || strings.Contains(log, server.server.URL) || strings.Contains(log, testAccount.Identity) {
		t.Fatal("unsafe session log")
	}
	f, err := g.policy.Open(g.dir, "status.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || !bytes.Contains(data, []byte(TunnelConnected)) || bytes.Contains(data, []byte(server.credential)) || bytes.Contains(data, []byte(server.server.URL)) {
		t.Fatal("status must contain only code and time", err)
	}
}

func TestWindowsGateVersions(t *testing.T) {
	if !errors.Is(exchangeWindowsVersion(nil, "unknown", true), errTunnelProtocol) {
		t.Fatal("accepted unknown build")
	}
	for _, version := range []string{"v1", "v2", "", strings.Repeat("x", 129)} {
		left, right := net.Pipe()
		done := make(chan error, 1)
		go func() { done <- exchangeWindowsVersion(left, "v1", true) }()
		err := exchangeWindowsVersion(right, version, false)
		if err != nil {
			_ = right.Close()
		}
		other := <-done
		_ = left.Close()
		_ = right.Close()
		if (err == nil) != (version == "v1") || (other == nil) != (version == "v1") {
			t.Fatal("bad version agreement", err, other)
		}
	}
}

func TestWindowsGateAsksForAnOrdinaryTokenBeforeAnythingElse(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	self, err := winsec.UserSID(token)
	if err != nil {
		t.Fatal(err)
	}
	asked := false
	refuse := func(windows.Token) error { asked = true; return errGateRecord }
	if _, err := checkGateToken(token, self, refuse); err == nil || !asked {
		t.Fatalf("a token the ordinary check refuses was accepted (asked %v)", asked)
	}
	if _, err := checkGateToken(token, self, nil); err == nil {
		t.Fatal("no ordinary check was accepted")
	}
}
