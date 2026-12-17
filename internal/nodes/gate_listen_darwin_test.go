//go:build darwin

package nodes

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const peerHelperEnv = "TASKTO_TEST_PEER_HELPER"

func TestPeerHelperProcess(t *testing.T) {
	path := os.Getenv(peerHelperEnv)
	if path == "" {
		t.Skip("helper process")
	}
	hold, _ := strconv.Atoi(os.Getenv(peerHelperEnv + "_HOLD"))
	var conns []net.Conn
	for range max(hold, 1) {
		conn, err := dialRetry(path)
		if err != nil {
			os.Exit(2)
		}
		_, _ = conn.Write([]byte("secret"))
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		var b [1]byte
		if _, err := conn.Read(b[:]); !errors.Is(err, io.EOF) && !errors.Is(err, unix.ECONNRESET) {
			os.Exit(3)
		}
	}
	os.Exit(0)
}

func testUID() uint32 { return uint32(os.Geteuid() & math.MaxInt32) }

func testPID(pid int) int32 { return int32(pid & math.MaxInt32) }

func dialRetry(path string) (net.Conn, error) {
	var err error
	for range 100 {
		var conn net.Conn
		if conn, err = net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"}); err == nil {
			return conn, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, err
}

func startPeerHelper(t *testing.T, path string, hold int) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestPeerHelperProcess$")
	cmd.Env = append(os.Environ(), peerHelperEnv+"="+path, peerHelperEnv+"_HOLD="+strconv.Itoa(hold))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func ownVersion(t *testing.T) uint32 {
	t.Helper()
	a, _ := unixPair(t)
	raw, _ := a.SyscallConn()
	var token peerToken
	var err error
	_ = raw.Control(func(fd uintptr) { token, err = socketPeerToken(int(fd)) })
	if err != nil {
		t.Fatal(err)
	}
	return token.Version
}

func ownExpectation(t *testing.T) peerExpectation {
	t.Helper()
	start, err := processStartTime(testPID(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	return peerExpectation{UID: testUID(), PID: testPID(os.Getpid()), Version: ownVersion(t), Start: start}
}

func openGateListener(t *testing.T) (*gateListener, string) {
	t.Helper()
	dir := shortDir(t)
	listener, err := listenGateLink(dir, testUID())
	if err != nil {
		t.Fatal(err)
	}
	return listener, filepath.Join(dir, gateLinkSocket)
}

func acceptWithin(listener *gateListener, want peerExpectation, probe peerProbe, d time.Duration) (*net.UnixConn, error) {
	return acceptNodePeer(context.Background(), listener, want, probe, time.Now().Add(d))
}

func holdClient(t *testing.T, path string) (release func(), result <-chan error) {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	done := make(chan error, 1)
	go func() {
		conn, err := dialRetry(path)
		if err == nil {
			defer conn.Close()
			_, err = conn.Write([]byte("hello"))
			<-gate
		}
		done <- err
	}()
	return release, done
}

func TestTheExpectedPeerIsServedAndTheListenerCloses(t *testing.T) {
	listener, path := openGateListener(t)
	release, done := holdClient(t, path)
	conn, err := acceptWithin(listener, ownExpectation(t), systemPeerProbe, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("%q %v", buf, err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := net.Dial("unix", path); err == nil {
		t.Fatal("the listener still accepts")
	}
}

type acceptResult struct {
	conn *net.UnixConn
	err  error
}

func acceptInBackground(listener *gateListener, want peerExpectation, d time.Duration) <-chan acceptResult {
	out := make(chan acceptResult, 1)
	go func() {
		conn, err := acceptWithin(listener, want, systemPeerProbe, d)
		out <- acceptResult{conn, err}
	}()
	return out
}

func TestAnotherProcessOfTheSameUserIsClosedAndTheRightPeerStillServed(t *testing.T) {
	listener, path := openGateListener(t)
	attacker := startPeerHelper(t, path, 1)
	accepted := acceptInBackground(listener, ownExpectation(t), 20*time.Second)
	if err := attacker.Wait(); err != nil {
		t.Fatalf("the attacker was not closed without an answer: %v", err)
	}
	release, done := holdClient(t, path)
	res := <-accepted
	if res.err != nil {
		t.Fatal(res.err)
	}
	release()
	res.conn.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAFloodOfConnectionsFromAnotherProcessCannotStarveThePeer(t *testing.T) {
	listener, path := openGateListener(t)
	flood := startPeerHelper(t, path, 60)
	accepted := acceptInBackground(listener, ownExpectation(t), 20*time.Second)
	release, done := holdClient(t, path)
	res := <-accepted
	if res.err != nil {
		t.Fatal(res.err)
	}
	release()
	res.conn.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = flood.Process.Kill()
}

func TestAPeerOfAnotherUserIdentityIsRefused(t *testing.T) {
	listener, path := openGateListener(t)
	want := ownExpectation(t)
	want.UID++
	release, _ := holdClient(t, path)
	defer release()
	if _, err := acceptWithin(listener, want, systemPeerProbe, 400*time.Millisecond); err == nil {
		t.Fatal("a peer with another uid was served")
	}
}

func TestAReusedPidWithAnotherStartTimeIsRefused(t *testing.T) {
	listener, path := openGateListener(t)
	want := ownExpectation(t)
	want.Start = "1.000000"
	release, _ := holdClient(t, path)
	defer release()
	if _, err := acceptWithin(listener, want, systemPeerProbe, 400*time.Millisecond); err == nil {
		t.Fatal("a peer with another start time was served")
	}
}

func TestAClientThatConnectsAndClosesAtOnceIsRefusedAndTheNextIsServed(t *testing.T) {
	listener, path := openGateListener(t)
	for range 3 {
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	release, done := holdClient(t, path)
	conn, err := acceptWithin(listener, ownExpectation(t), systemPeerProbe, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	release()
	conn.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestThePeerPidFailsOnceTheClientHasClosed(t *testing.T) {
	listener, path := openGateListener(t)
	client, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client.Close()
	time.Sleep(100 * time.Millisecond)
	if err := systemPeerProbe.checkConn(server, ownExpectation(t)); !errors.Is(err, errPeerRefused) {
		t.Fatalf("a closed peer passed: %v", err)
	}
}

func goodToken(int) (peerToken, error) { return peerToken{501, 10, 7}, nil }

func TestAPidThatChangesBetweenTheTwoReadsIsRefused(t *testing.T) {
	want := peerExpectation{UID: 501, PID: 10, Version: 7, Start: "1.000000"}
	reads := 0
	probe := peerProbe{
		uid: func(int) (uint32, error) { return 501, nil },
		pid: func(int) (int32, error) {
			reads++
			if reads == 1 {
				return 10, nil
			}
			return 11, nil
		},
		token: goodToken,
		start: func(int32) (string, error) { return "1.000000", nil },
	}
	if err := probe.check(0, want); !errors.Is(err, errPeerRefused) || reads != 2 {
		t.Fatalf("%v after %d reads", err, reads)
	}
}

func TestEveryFailureOfAProbeRefuses(t *testing.T) {
	want := peerExpectation{UID: 501, PID: 10, Version: 7, Start: "1.000000"}
	good := peerProbe{
		uid:   func(int) (uint32, error) { return 501, nil },
		pid:   func(int) (int32, error) { return 10, nil },
		token: goodToken,
		start: func(int32) (string, error) { return "1.000000", nil },
	}
	if err := good.check(0, want); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("broken")
	cases := map[string]func(p *peerProbe){
		"uid read":   func(p *peerProbe) { p.uid = func(int) (uint32, error) { return 0, broken } },
		"root":       func(p *peerProbe) { p.uid = func(int) (uint32, error) { return 0, nil } },
		"pid read":   func(p *peerProbe) { p.pid = func(int) (int32, error) { return 0, broken } },
		"other pid":  func(p *peerProbe) { p.pid = func(int) (int32, error) { return 11, nil } },
		"start read": func(p *peerProbe) { p.start = func(int32) (string, error) { return "", broken } },
		"token read": func(p *peerProbe) { p.token = func(int) (peerToken, error) { return peerToken{}, broken } },
		"token pid":  func(p *peerProbe) { p.token = func(int) (peerToken, error) { return peerToken{501, 11, 7}, nil } },
		"token uid":  func(p *peerProbe) { p.token = func(int) (peerToken, error) { return peerToken{502, 10, 7}, nil } },
		"generation": func(p *peerProbe) { p.token = func(int) (peerToken, error) { return peerToken{501, 10, 8}, nil } },
		"other time": func(p *peerProbe) { p.start = func(int32) (string, error) { return "2.000000", nil } },
	}
	for name, mutate := range cases {
		p := good
		mutate(&p)
		if err := p.check(0, want); !errors.Is(err, errPeerRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, bad := range map[string]peerExpectation{
		"root": {UID: 0, PID: 10, Start: "1"}, "no pid": {UID: 501, Start: "1"}, "no start": {UID: 501, PID: 10, Version: 7}, "no generation": {UID: 501, PID: 10, Start: "1"},
	} {
		if err := good.check(0, bad); !errors.Is(err, errPeerRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheSecondPidReadFailingRefuses(t *testing.T) {
	want := peerExpectation{UID: 501, PID: 10, Version: 7, Start: "1.000000"}
	reads := 0
	probe := peerProbe{
		uid: func(int) (uint32, error) { return 501, nil },
		pid: func(int) (int32, error) {
			reads++
			if reads == 2 {
				return 0, unix.ENOTCONN
			}
			return 10, nil
		},
		token: goodToken,
		start: func(int32) (string, error) { return "1.000000", nil },
	}
	if err := probe.check(0, want); !errors.Is(err, errPeerRefused) {
		t.Fatal(err)
	}
}

func TestTheDeadlineAndTheContextEndTheAccept(t *testing.T) {
	listener, _ := openGateListener(t)
	if _, err := acceptWithin(listener, ownExpectation(t), systemPeerProbe, 100*time.Millisecond); err == nil {
		t.Fatal("no peer, yet served")
	}
	listener, _ = openGateListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	started := time.Now()
	if _, err := acceptNodePeer(ctx, listener, ownExpectation(t), systemPeerProbe, time.Now().Add(10*time.Second)); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatal("the cancellation waited for the deadline")
	}
}

func TestTheGateLinkDirectoryRules(t *testing.T) {
	uid := testUID()
	dir := shortDir(t)
	if _, err := listenGateLink(dir, uid+1); !errors.Is(err, errGateLink) {
		t.Fatalf("another owner: %v", err)
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := listenGateLink(dir, uid); !errors.Is(err, errGateLink) {
		t.Fatalf("writable by others: %v", err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(shortDir(t), "l")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := listenGateLink(link, uid); !errors.Is(err, errGateLink) {
		t.Fatalf("a link: %v", err)
	}
	if _, err := listenGateLink("relative", uid); !errors.Is(err, errGateLink) {
		t.Fatalf("relative: %v", err)
	}
}

func TestTheSocketIsOpenToAllAndAStaleOneIsReplaced(t *testing.T) {
	dir := shortDir(t)
	uid := testUID()
	first, err := listenGateLink(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, gateLinkSocket)
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil || st.Mode&07777 != 0666 {
		t.Fatalf("mode %o %v", st.Mode&07777, err)
	}
	first.SetUnlinkOnClose(false)
	first.Close()
	second, err := listenGateLink(dir, uid)
	if err != nil {
		t.Fatalf("a stale socket was not replaced: %v", err)
	}
	second.Close()
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenGateLink(dir, uid); !errors.Is(err, errGateLink) {
		t.Fatalf("a file in the socket's place: %v", err)
	}
}

func trustAncestors() error { return nil }

func TestPrepareMakesTheDirectoryTheGateOwns(t *testing.T) {
	dir := filepath.Join(shortDir(t), "g")
	uid, gid := testUID(), uint32(os.Getegid()&math.MaxInt32)
	if err := prepareGateLinkDirChecked(dir, uid, gid, trustAncestors); err != nil {
		t.Fatal(err)
	}
	if err := prepareGateLinkDirChecked(dir, uid, gid, trustAncestors); err != nil {
		t.Fatalf("a repeat: %v", err)
	}
	if err := checkGateLinkDir(dir, uid); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(shortDir(t), "l")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := prepareGateLinkDirChecked(link, uid, gid, trustAncestors); !errors.Is(err, errGateLink) {
		t.Fatalf("a link: %v", err)
	}
}

func TestPrepareChecksTheAncestorsBeforeItMakesAnything(t *testing.T) {
	dir := filepath.Join(shortDir(t), "g")
	untrusted := errors.New("an ancestor is writable by others")
	err := prepareGateLinkDirChecked(dir, testUID(), uint32(os.Getegid()&math.MaxInt32), func() error { return untrusted })
	if !errors.Is(err, errGateLink) || !errors.Is(err, untrusted) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a directory was made under untrusted ancestors: %v", err)
	}
	if err := prepareGateLinkDir(dir, testUID(), 0); !errors.Is(err, errGateLink) {
		t.Fatalf("the real ancestor check accepted a directory under the person's temporary folder: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a directory was made under ancestors the real check refuses: %v", err)
	}
}

func TestPrepareFollowsNoLinkAtAnyComponentOfThePath(t *testing.T) {
	real := shortDir(t)
	holder := shortDir(t)
	link := filepath.Join(holder, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	err := prepareGateLinkDirChecked(filepath.Join(link, "g"), testUID(), uint32(os.Getegid()&math.MaxInt32), trustAncestors)
	if !errors.Is(err, errGateLink) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(real, "g")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a directory was made through a link: %v", err)
	}
}

func TestPrepareRefusesADirectoryWhoseAccessListGrantsWrite(t *testing.T) {
	dir := filepath.Join(shortDir(t), "g")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow add_file,delete_child", dir).CombinedOutput(); err != nil {
		t.Skipf("no access lists here: %v %s", err, out)
	}
	if err := prepareGateLinkDirChecked(dir, testUID(), uint32(os.Getegid()&math.MaxInt32), trustAncestors); !errors.Is(err, errGateLink) {
		t.Fatalf("got %v", err)
	}
}

func TestTheProcessStartTimeOfAPidThatDoesNotExistIsAnError(t *testing.T) {
	if _, err := processStartTime(0); err == nil {
		t.Fatal("pid 0")
	}
	cmd := exec.Command("/usr/bin/true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := processStartTime(testPID(cmd.Process.Pid)); err == nil {
		t.Fatal("a process that has gone")
	}
}

func TestAReusedPidWithAnotherGenerationOnALiveEndpointIsRefused(t *testing.T) {
	listener, path := openGateListener(t)
	want := ownExpectation(t)
	want.Version++
	release, _ := holdClient(t, path)
	defer release()
	if _, err := acceptWithin(listener, want, systemPeerProbe, 400*time.Millisecond); err == nil {
		t.Fatal("a peer of another process generation was served")
	}
}

func TestASecondListenWhileTheFirstIsOpenIsRefusedAndLeavesItsSocket(t *testing.T) {
	dir := shortDir(t)
	uid := testUID()
	first, err := listenGateLink(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listenGateLink(dir, uid); !errors.Is(err, errGateLink) {
		t.Fatalf("a second listen: %v", err)
	}
	conn, err := net.Dial("unix", filepath.Join(dir, gateLinkSocket))
	if err != nil {
		t.Fatalf("the first listener lost its socket: %v", err)
	}
	conn.Close()
	first.Close()
	second, err := listenGateLink(dir, uid)
	if err != nil {
		t.Fatalf("after the first closed: %v", err)
	}
	second.Close()
}

func TestACancellationAfterTheCheckStillEndsTheAccept(t *testing.T) {
	listener, path := openGateListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	release, _ := holdClient(t, path)
	defer release()
	probe := systemPeerProbe
	inner := probe.start
	probe.start = func(pid int32) (string, error) {
		cancel()
		return inner(pid)
	}
	if conn, err := acceptNodePeer(ctx, listener, ownExpectation(t), probe, time.Now().Add(5*time.Second)); !errors.Is(err, context.Canceled) {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("%v", err)
	}
}
