//go:build darwin

package nodes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

const (
	nodeHelperEnv  = "TASKTO_TEST_NODE_HELPER"
	childFDEnv     = "TASKTO_TEST_CHILD_FD"
	pinnedIdentity = "0123456789abcdef0123456789abcdef"
)

func noAncestors(string, linkGate) error { return nil }

func pinnedGate(uid uint32) linkGateFunc {
	return func(context.Context) (linkGate, error) { return linkGate{UID: uid}, nil }
}

func testDial(dir string) nodeGateDial {
	return nodeGateDial{
		dir:       dir,
		own:       testUID() + 1,
		gate:      pinnedGate(testUID()),
		idLow:     1,
		idHigh:    math.MaxInt32,
		ancestors: noAncestors,
		probe:     systemPeerProbe,
		claimed:   new(atomic.Bool),
	}
}

func TestNodeHelperProcess(t *testing.T) {
	dir := os.Getenv(nodeHelperEnv)
	if dir == "" {
		t.Skip("helper process")
	}
	fmt.Println("version", ownVersion(t))
	opts := NodeOptions{Link: func(*NodeLink) { fmt.Println("linked") }}
	err := enterNode(testDial(dir), func() error { return nil }, opts)
	fmt.Println("ended", err != nil)
	os.Exit(0)
}

func TestChildDescriptorHelper(t *testing.T) {
	text := os.Getenv(childFDEnv)
	if text == "" {
		t.Skip("helper process")
	}
	fd, _ := strconv.Atoi(text)
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); errors.Is(err, unix.EBADF) {
		os.Exit(0)
	}
	os.Exit(5)
}

func startNodeHelper(t *testing.T, dir string) (*exec.Cmd, <-chan string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestNodeHelperProcess$")
	cmd.Env = append(os.Environ(), nodeHelperEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	lines := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	return cmd, lines
}

func nextLine(t *testing.T, lines <-chan string, prefix string) string {
	t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the node ended before %q", prefix)
			}
			if strings.HasPrefix(line, prefix) {
				return strings.TrimSpace(strings.TrimPrefix(line, prefix))
			}
		case <-timeout:
			t.Fatalf("no %q from the node", prefix)
		}
	}
}

func gateHalf(t *testing.T, conn *net.UnixConn, pin bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	if err := receiveFrame("node", conn, nodeCompatibility, deadline); err != nil {
		t.Fatal(err)
	}
	if err := sendFrame(conn, gateCompatibility, deadline); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var ack [1]byte
	if n, err := readNoRights(conn, ack[:]); n != 1 || err != nil || ack[0] != nodeAckByte {
		t.Fatalf("acknowledgement %v %v", n, err)
	}
	if pin {
		if _, err := conn.Write(encodePinFrame(cliowner.Account{User: 7, Identity: pinnedIdentity}, testMark)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAGateAndANodeShakeHandsInOneProcessTree(t *testing.T) {
	listener, path := openGateListener(t)
	cmd, lines := startNodeHelper(t, filepath.Dir(path))
	version, err := strconv.ParseUint(nextLine(t, lines, "version "), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	pid := testPID(cmd.Process.Pid)
	start, err := processStartTime(pid)
	if err != nil {
		t.Fatal(err)
	}
	want := peerExpectation{UID: testUID(), PID: pid, Version: uint32(version), Start: start}
	conn, err := acceptWithin(listener, want, systemPeerProbe, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	gateHalf(t, conn, true)
	nextLine(t, lines, "linked")
	_ = conn.Close()
	if nextLine(t, lines, "ended") != "true" {
		t.Fatal("the node kept serving after the gate left")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestANodeThatTheGateDoesNotExpectIsClosedAndSeesNoGateByte(t *testing.T) {
	listener, path := openGateListener(t)
	cmd, lines := startNodeHelper(t, filepath.Dir(path))
	nextLine(t, lines, "version ")
	want := ownExpectation(t)
	if _, err := acceptWithin(listener, want, systemPeerProbe, 700*time.Millisecond); err == nil {
		t.Fatal("a process other than the expected node was served")
	}
	if nextLine(t, lines, "ended") != "true" {
		t.Fatal("the node did not end")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestTheNodeRefusesAnUntrustedGateDirectory(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, link *nodeGateDial)
	}{
		{"owned by the person", func(t *testing.T, link *nodeGateDial) { link.own = testUID() }},
		{"mode 0700", func(t *testing.T, link *nodeGateDial) {
			if err := os.Chmod(link.dir, 0700); err != nil {
				t.Fatal(err)
			}
		}},
		{"writable by everyone", func(t *testing.T, link *nodeGateDial) {
			if err := os.Chmod(link.dir, 0777); err != nil {
				t.Fatal(err)
			}
		}},
		{"a link", func(t *testing.T, link *nodeGateDial) {
			alias := link.dir + "-alias"
			if err := os.Symlink(link.dir, alias); err != nil {
				t.Fatal(err)
			}
			link.dir = alias
		}},
		{"not clean", func(t *testing.T, link *nodeGateDial) { link.dir += "/../" + filepath.Base(link.dir) }},
		{"relative", func(t *testing.T, link *nodeGateDial) { link.dir = filepath.Base(link.dir) }},
		{"ancestors refused", func(t *testing.T, link *nodeGateDial) {
			link.ancestors = func(string, linkGate) error { return errNodeLinkUntrusted }
		}},
		{"a socket that is a file", func(t *testing.T, link *nodeGateDial) {
			path := filepath.Join(link.dir, gateLinkSocket)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0666); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, path := openGateListener(t)
			defer listener.Close()
			link := testDial(filepath.Dir(path))
			tc.mutate(t, &link)
			started := time.Now()
			conn, err := link.connect(context.Background(), time.Now().Add(10*time.Second))
			if err == nil {
				conn.Close()
				t.Fatal("the node connected to an untrusted directory")
			}
			if !errors.Is(err, errNodeLinkUntrusted) || time.Since(started) > 2*time.Second {
				t.Fatalf("not refused at once: %v after %v", err, time.Since(started))
			}
		})
	}
}

func TestTheRootAncestorsOfTheRealDirectoryAreTrusted(t *testing.T) {
	if err := checkRootAncestors(gateLinkDir, linkGate{UID: nodeGateIDLow}); err != nil {
		t.Fatalf("%s: %v", gateLinkDir, err)
	}
	if err := checkRootAncestors("/var/run/taskto-gate", linkGate{UID: nodeGateIDLow}); err == nil {
		t.Fatal("a path through the /var link was trusted")
	}
	if err := checkRootAncestors(filepath.Join(os.TempDir(), "x", "y"), linkGate{UID: nodeGateIDLow}); err == nil {
		t.Fatal("a directory of the person was trusted as an ancestor")
	}
}

func TestTheNodeWaitsForTheGateAndRetries(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, gateLinkSocket)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	type outcome struct {
		conn *net.UnixConn
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		link := testDial(dir)
		link.probe = fakeGatePeer(testUID())
		conn, err := link.connect(context.Background(), time.Now().Add(15*time.Second))
		done <- outcome{conn, err}
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case res := <-done:
		t.Fatalf("connected to a dead socket: %v", res.err)
	default:
	}
	listener, err := listenGateLink(dir, testUID())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	res.conn.Close()
}

func TestTheNodeGivesUpAtItsDeadline(t *testing.T) {
	dir := shortDir(t)
	started := time.Now()
	if _, err := testDial(dir).connect(context.Background(), time.Now().Add(400*time.Millisecond)); err == nil {
		t.Fatal("connected to nothing")
	}
	if elapsed := time.Since(started); elapsed < 300*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("gave up after %v", elapsed)
	}
}

func TestTheNodeStopsRetryingWhenItsContextEnds(t *testing.T) {
	dir := shortDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	if _, err := testDial(dir).connect(ctx, time.Now().Add(20*time.Second)); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

func TestTheNodeSendsNothingToAPeerThatIsNotTheGate(t *testing.T) {
	listener, path := openGateListener(t)
	defer listener.Close()
	link := testDial(filepath.Dir(path))
	link.probe.uid = func(int) (uint32, error) { return testUID() + 1, nil }
	received := make(chan int, 8)
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			n, _ := io.Copy(io.Discard, conn)
			received <- int(n)
			conn.Close()
		}
	}()
	if _, err := link.connect(context.Background(), time.Now().Add(500*time.Millisecond)); !errors.Is(err, errNodeLinkPeer) {
		t.Fatalf("%v", err)
	}
	select {
	case n := <-received:
		if n != 0 {
			t.Fatalf("%d bytes reached a peer that is not the gate", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the listener saw no connection")
	}
}

func TestEveryFailureOfTheGatePeerCheckRefuses(t *testing.T) {
	owner := testUID()
	good := peerProbe{
		uid:   func(int) (uint32, error) { return owner, nil },
		pid:   func(int) (int32, error) { return 4242, nil },
		token: func(int) (peerToken, error) { return peerToken{EUID: owner, PID: 4242, Version: 1}, nil },
		start: func(int32) (string, error) { return "1.000000", nil },
	}
	if err := good.checkGate(0, owner); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("broken")
	var calls atomic.Int32
	for name, change := range map[string]func(*peerProbe){
		"uid error":       func(p *peerProbe) { p.uid = func(int) (uint32, error) { return 0, broken } },
		"another uid":     func(p *peerProbe) { p.uid = func(int) (uint32, error) { return owner + 1, nil } },
		"pid error":       func(p *peerProbe) { p.pid = func(int) (int32, error) { return 0, broken } },
		"the node itself": func(p *peerProbe) { p.pid = func(int) (int32, error) { return testPID(os.Getpid()), nil } },
		"token error":     func(p *peerProbe) { p.token = func(int) (peerToken, error) { return peerToken{}, broken } },
		"token pid": func(p *peerProbe) {
			p.token = func(int) (peerToken, error) { return peerToken{EUID: owner, PID: 1}, nil }
		},
		"token uid": func(p *peerProbe) {
			p.token = func(int) (peerToken, error) { return peerToken{EUID: 0, PID: 4242}, nil }
		},
		"no start time": func(p *peerProbe) { p.start = func(int32) (string, error) { return "", broken } },
		"the pid changes": func(p *peerProbe) {
			p.pid = func(int) (int32, error) {
				if calls.Add(1) == 1 {
					return 4242, nil
				}
				return 4243, nil
			}
		},
		"the peer is gone": func(p *peerProbe) { p.pid = func(int) (int32, error) { return 0, unix.ENOTCONN } },
	} {
		calls.Store(0)
		probe := good
		change(&probe)
		if err := probe.checkGate(0, owner); !errors.Is(err, errNodeLinkPeer) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheNodeTakesTheGateUIDFromTheResolverAndNotFromTheDirectory(t *testing.T) {
	listener, path := openGateListener(t)
	defer listener.Close()
	impostor := testDial(filepath.Dir(path))
	impostor.probe = fakeGatePeer(testUID())
	impostor.own = testUID() + 2
	impostor.gate = pinnedGate(testUID() + 1)
	started := time.Now()
	if conn, err := impostor.connect(context.Background(), time.Now().Add(10*time.Second)); err == nil {
		conn.Close()
		t.Fatal("the node trusted a directory, a socket and a peer that all agree on a uid other than the pinned one")
	} else if !errors.Is(err, errNodeLinkUntrusted) || time.Since(started) > 2*time.Second {
		t.Fatalf("not refused at once: %v after %v", err, time.Since(started))
	}
	genuine := testDial(filepath.Dir(path))
	genuine.probe = fakeGatePeer(testUID())
	conn, err := genuine.connect(context.Background(), time.Now().Add(5*time.Second))
	if err != nil {
		t.Fatalf("the control, with the pinned uid the directory has: %v", err)
	}
	conn.Close()
}

func TestTheNodeRefusesAGateIdentityItCannotTrust(t *testing.T) {
	failed := errors.New("no such account")
	for _, tc := range []struct {
		name   string
		mutate func(link *nodeGateDial)
	}{
		{"the lookup fails", func(link *nodeGateDial) {
			link.gate = func(context.Context) (linkGate, error) { return linkGate{}, failed }
		}},
		{"no resolver", func(link *nodeGateDial) { link.gate = nil }},
		{"root", func(link *nodeGateDial) { link.gate = pinnedGate(0) }},
		{"the person's own uid", func(link *nodeGateDial) { link.own = testUID() }},
		{"below the gate range", func(link *nodeGateDial) {
			link.idLow, link.idHigh = testUID()+1, testUID()+9
		}},
		{"above the gate range", func(link *nodeGateDial) {
			link.idLow, link.idHigh = testUID()-9, testUID()-1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, path := openGateListener(t)
			defer listener.Close()
			link := testDial(filepath.Dir(path))
			link.probe = fakeGatePeer(testUID())
			tc.mutate(&link)
			if conn, err := link.connect(context.Background(), time.Now().Add(10*time.Second)); err == nil {
				conn.Close()
				t.Fatal("the node dialled with an identity it cannot trust")
			} else if !errors.Is(err, errNodeLinkUntrusted) {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestTheNodeAskedTheResolverOnceForManyAttempts(t *testing.T) {
	dir := shortDir(t)
	var calls atomic.Int32
	link := testDial(dir)
	link.gate = func(context.Context) (linkGate, error) {
		calls.Add(1)
		return linkGate{UID: testUID()}, nil
	}
	if _, err := link.connect(context.Background(), time.Now().Add(400*time.Millisecond)); err == nil {
		t.Fatal("connected to nothing")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("the gate's account was looked up %d times", got)
	}
}

func TestAnAncestorTheGateAccountCanWriteIsRefused(t *testing.T) {
	var parent unix.Stat_t
	if err := unix.Lstat(filepath.Dir(gateLinkDir), &parent); err != nil {
		t.Fatal(err)
	}
	if parent.Mode&unix.S_IWGRP == 0 || parent.Gid > 1 {
		t.Skipf("%s is not group-writable by wheel or daemon here", filepath.Dir(gateLinkDir))
	}
	if err := checkRootAncestors(gateLinkDir, linkGate{UID: nodeGateIDLow}); err != nil {
		t.Fatalf("the control, a gate account outside the group: %v", err)
	}
	member := linkGate{UID: nodeGateIDLow, Groups: []uint32{nodeGateIDLow, parent.Gid}}
	if err := checkRootAncestors(gateLinkDir, member); !errors.Is(err, errNodeLinkUntrusted) {
		t.Fatalf("a gate account in the group that writes %s: %v", filepath.Dir(gateLinkDir), err)
	}
}

func privilegedNode(t *testing.T) {
	t.Helper()
	if os.Getenv("TASKTO_MACOS_PRIVILEGED") != "1" {
		t.Skip("the privileged job sets TASKTO_MACOS_PRIVILEGED=1 and runs this as root")
	}
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Fatal("the privileged job must run this test as root")
	}
}

func TestPrivilegedTheNodeRefusesASocketOfAnotherOwnerThanTheDirectory(t *testing.T) {
	privilegedNode(t)
	const gate, other = 345, 346
	listener, path := openGateListener(t)
	defer listener.Close()
	dir := filepath.Dir(path)
	own := testUID() + 1
	if own == gate || own == other {
		t.Fatal("the fixture's uids collide")
	}
	link := testDial(dir)
	link.own = own
	link.gate = pinnedGate(gate)
	link.probe = fakeGatePeer(gate)
	chownBoth := func(dirUID, socketUID int) {
		t.Helper()
		if err := os.Lchown(dir, dirUID, 0); err != nil {
			t.Fatal(err)
		}
		if err := os.Lchown(path, socketUID, 0); err != nil {
			t.Fatal(err)
		}
	}
	chownBoth(gate, gate)
	conn, err := link.connect(context.Background(), time.Now().Add(5*time.Second))
	if err != nil {
		t.Fatalf("the control, a directory, a socket and a peer of the pinned uid: %v", err)
	}
	conn.Close()
	for name, owners := range map[string][2]int{
		"socket of another owner":    {gate, other},
		"socket of root":             {gate, 0},
		"directory of another owner": {other, gate},
	} {
		chownBoth(owners[0], owners[1])
		started := time.Now()
		if conn, err := link.connect(context.Background(), time.Now().Add(10*time.Second)); err == nil {
			conn.Close()
			t.Fatalf("%s: the node connected", name)
		} else if !errors.Is(err, errNodeLinkUntrusted) || time.Since(started) > 2*time.Second {
			t.Fatalf("%s: not refused at once: %v after %v", name, err, time.Since(started))
		}
	}
}

func TestPrivilegedAnAncestorThatTheGateAccountCanWriteIsRefusedAndOneItCannotIsTrusted(t *testing.T) {
	privilegedNode(t)
	root, err := os.MkdirTemp("/Library", "taskto-ci-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.Chown(root, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0775); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "gate")
	if err := checkRootAncestors(dir, linkGate{UID: 345, Groups: []uint32{345, 12}}); err != nil {
		t.Fatalf("a root directory that group wheel may write, for a gate account outside wheel: %v", err)
	}
	if err := checkRootAncestors(dir, linkGate{UID: 345, Groups: []uint32{345, 0}}); !errors.Is(err, errNodeLinkUntrusted) {
		t.Fatalf("a gate account in wheel, which writes the directory: %v", err)
	}
}

func TestTheLinkDescriptorIsCloseOnExecAndNoChildCanUseIt(t *testing.T) {
	listener, path := openGateListener(t)
	defer listener.Close()
	dial := testDial(filepath.Dir(path))
	dial.probe = fakeGatePeer(testUID())
	conn, err := dial.connect(context.Background(), time.Now().Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	raw, err := conn.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var link int
	var flags int
	if err := raw.Control(func(fd uintptr) {
		link = int(fd)
		flags, _ = unix.FcntlInt(fd, unix.F_GETFD, 0)
	}); err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatal("the node's link is not close-on-exec")
	}
	if code := runChildDescriptorHelper(t, link); code != 0 {
		t.Fatalf("a child process still has the node's link: exit %d", code)
	}

	leaky, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(leaky[0])
	defer unix.Close(leaky[1])
	if code := runChildDescriptorHelper(t, leaky[0]); code != 5 {
		t.Fatalf("the control descriptor was not inherited, so the check proves nothing: exit %d", code)
	}
}

func runChildDescriptorHelper(t *testing.T, fd int) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^TestChildDescriptorHelper$")
	cmd.Env = append(os.Environ(), childFDEnv+"="+strconv.Itoa(fd))
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

func TestOnlyOneEntryClaimsTheLinkAndProtectionComesFirst(t *testing.T) {
	dir := shortDir(t)
	link := testDial(dir)
	refused := errors.New("not protected")
	connected := false
	link.probe.uid = func(int) (uint32, error) { connected = true; return 0, errors.New("unreachable") }
	if err := enterNode(link, func() error { return refused }, NodeOptions{}); !errors.Is(err, refused) {
		t.Fatalf("%v", err)
	}
	if connected {
		t.Fatal("the node dialled before it was protected")
	}
	if err := enterNode(link, func() error { t.Error("a second entry reached protection"); return nil }, NodeOptions{}); !errors.Is(err, errNodeLinkClaimed) {
		t.Fatalf("%v", err)
	}
}

func fakeGatePeer(owner uint32) peerProbe {
	return peerProbe{
		uid:   func(int) (uint32, error) { return owner, nil },
		pid:   func(int) (int32, error) { return 99999, nil },
		token: func(int) (peerToken, error) { return peerToken{EUID: owner, PID: 99999, Version: 1}, nil },
		start: func(int32) (string, error) { return "1.000000", nil },
	}
}

func nodeAgainstScriptedGate(t *testing.T, opts NodeOptions, script func(*net.UnixConn)) error {
	t.Helper()
	listener, path := openGateListener(t)
	defer listener.Close()
	link := testDial(filepath.Dir(path))
	link.probe = fakeGatePeer(testUID())
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		defer conn.Close()
		script(conn)
	}()
	deadline := time.Now().Add(3 * time.Second)
	conn, err := link.connect(context.Background(), deadline)
	if err != nil {
		t.Fatal(err)
	}
	return runNodeLink(context.Background(), opts, conn, deadline)
}

func drainedBytes(c *net.UnixConn) int {
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _ := io.Copy(io.Discard, c)
	return int(n)
}

func TestTheNodeRefusesAGateThatBreaksTheHandshake(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script func(c *net.UnixConn, afterFrame chan<- int)
		check  func(err error) bool
	}{
		{
			"wrong frame",
			func(c *net.UnixConn, afterFrame chan<- int) {
				_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
				_, _ = c.Write([]byte("taskto-gate\x00\x00\x00\x99"))
				afterFrame <- drainedBytes(c)
			},
			func(err error) bool { return strings.Contains(err.Error(), "incompatible peer frame") },
		},
		{
			"closed after the node's frame",
			func(c *net.UnixConn, afterFrame chan<- int) {
				_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
				_ = c.CloseWrite()
				afterFrame <- drainedBytes(c)
			},
			func(err error) bool { return errors.Is(err, io.ErrUnexpectedEOF) },
		},
		{
			"data after frame",
			func(c *net.UnixConn, afterFrame chan<- int) {
				_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
				_, _ = c.Write(append(append([]byte{}, gateCompatibility...), 'x'))
				afterFrame <- drainedBytes(c)
			},
			func(err error) bool {
				return strings.Contains(err.Error(), "unexpected data from the gate after its frame")
			},
		},
		{
			"a descriptor",
			func(c *net.UnixConn, afterFrame chan<- int) {
				_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
				spare, err := os.Open(os.DevNull)
				if err != nil {
					afterFrame <- -1
					return
				}
				defer spare.Close()
				_, _, _ = c.WriteMsgUnix(gateCompatibility, unix.UnixRights(int(spare.Fd())), nil)
				afterFrame <- drainedBytes(c)
			},
			func(err error) bool { return errors.Is(err, errPeerRights) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			afterFrame := make(chan int, 1)
			err := nodeAgainstScriptedGate(t, NodeOptions{}, func(c *net.UnixConn) { tc.script(c, afterFrame) })
			if err == nil {
				t.Fatal("the node accepted the gate")
			}
			if !tc.check(err) {
				t.Fatalf("not the handshake's own refusal: %v", err)
			}
			select {
			case n := <-afterFrame:
				if n != 0 {
					t.Fatalf("the node sent %d bytes after the broken frame, an acknowledgement among them", n)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the gate saw no end of the link")
			}
		})
	}
}

func TestTheNodeClosesTheLinkWhenItsSweepFailsOrTheGateSendsNoPin(t *testing.T) {
	sweepFailed := errors.New("sweep failed")
	sawEnd := make(chan error, 1)
	script := func(c *net.UnixConn) {
		gateHalf(t, c, false)
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		var b [1]byte
		_, err := c.Read(b[:])
		sawEnd <- err
	}
	err := nodeAgainstScriptedGate(t, NodeOptions{Sweep: func() error { return sweepFailed }}, script)
	if !errors.Is(err, sweepFailed) {
		t.Fatalf("%v", err)
	}
	if end := <-sawEnd; !errors.Is(end, io.EOF) {
		t.Fatalf("the gate saw %v, not the end of the link", end)
	}
	if err := nodeAgainstScriptedGate(t, NodeOptions{}, func(c *net.UnixConn) { gateHalf(t, c, false) }); err == nil {
		t.Fatal("the node served with no pairing pin")
	}
}

func TestAnAncestorThatAnAccessListLetsAnotherAccountWriteIsRefused(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(root, "a")
	if err := os.Mkdir(parent, 0755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "gate")
	own := uint32(os.Getuid())
	ownedByRootOrMe := func(uid uint32) bool { return uid == 0 || uid == own }
	gate := linkGate{UID: nodeGateIDLow}
	if err := walkAncestors(dir, gate, root, ownedByRootOrMe, cliworker.PathWritableByACL); err != nil {
		t.Fatalf("a chain with no access list: %v", err)
	}
	for _, right := range []string{"add_file", "add_subdirectory", "delete_child", "writeattr", "writeextattr", "writesecurity", "chown"} {
		if out, err := exec.Command("/bin/chmod", "+a", "everyone allow "+right, parent).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", right, err, out)
		}
		if err := walkAncestors(dir, gate, root, ownedByRootOrMe, cliworker.PathWritableByACL); !errors.Is(err, errNodeLinkUntrusted) {
			t.Fatalf("%s through an access list: %v", right, err)
		}
		if out, err := exec.Command("/bin/chmod", "-N", parent).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if out, err := exec.Command("/bin/chmod", "+a", "everyone deny add_file", parent).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := walkAncestors(dir, gate, root, ownedByRootOrMe, cliworker.PathWritableByACL); err != nil {
		t.Fatalf("a deny entry: %v", err)
	}
	if out, err := exec.Command("/bin/chmod", "-N", parent).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow add_file,file_inherit,only_inherit", parent).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := walkAncestors(dir, gate, root, ownedByRootOrMe, cliworker.PathWritableByACL); err != nil {
		t.Fatalf("an inherit-only entry, which does not apply to the directory itself: %v", err)
	}
	if err := walkAncestors(dir, gate, root, ownedByRootOrMe, func(string) (bool, error) { return false, errors.New("unreadable") }); !errors.Is(err, errNodeLinkUntrusted) {
		t.Fatalf("an unreadable access list: %v", err)
	}
}
