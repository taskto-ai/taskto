//go:build darwin

package nodes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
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
)

const (
	nodeHelperEnv  = "TASKTO_TEST_NODE_HELPER"
	childFDEnv     = "TASKTO_TEST_CHILD_FD"
	pinnedIdentity = "0123456789abcdef0123456789abcdef"
)

func noAncestors(string) error { return nil }

func testDial(dir string) nodeGateDial {
	return nodeGateDial{dir: dir, own: testUID() + 1, ancestors: noAncestors, probe: systemPeerProbe, claimed: new(atomic.Bool)}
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
		if _, err := conn.Write(encodePinFrame(cliowner.Account{User: 7, Identity: pinnedIdentity})); err != nil {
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
			link.ancestors = func(string) error { return errNodeLinkUntrusted }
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
	if err := checkRootAncestors(gateLinkDir); err != nil {
		t.Fatalf("%s: %v", gateLinkDir, err)
	}
	if err := checkRootAncestors("/var/run/taskto-gate"); err == nil {
		t.Fatal("a path through the /var link was trusted")
	}
	if err := checkRootAncestors(filepath.Join(os.TempDir(), "x", "y")); err == nil {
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

func TestTheNodeRefusesASocketOfAnotherOwnerThanTheDirectory(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give a socket another owner")
	}
	listener, path := openGateListener(t)
	defer listener.Close()
	if err := os.Lchown(path, int(testUID())+1, 0); err != nil {
		t.Fatal(err)
	}
	link := testDial(filepath.Dir(path))
	link.own = testUID() + 2
	if _, err := link.connect(context.Background(), time.Now().Add(2*time.Second)); !errors.Is(err, errNodeLinkUntrusted) {
		t.Fatalf("%v", err)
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

func TestTheNodeRefusesAGateThatBreaksTheHandshake(t *testing.T) {
	for name, script := range map[string]func(*net.UnixConn){
		"wrong frame": func(c *net.UnixConn) {
			_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
			_, _ = c.Write([]byte("taskto-gate\x00\x00\x00\x99"))
			time.Sleep(200 * time.Millisecond)
		},
		"closed at once": func(c *net.UnixConn) {},
		"data after frame": func(c *net.UnixConn) {
			_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
			_, _ = c.Write(append(append([]byte{}, gateCompatibility...), 'x'))
			time.Sleep(200 * time.Millisecond)
		},
		"a descriptor": func(c *net.UnixConn) {
			_ = receiveFrame("node", c, nodeCompatibility, time.Now().Add(2*time.Second))
			spare, err := os.Open(os.DevNull)
			if err != nil {
				return
			}
			defer spare.Close()
			_, _, _ = c.WriteMsgUnix(gateCompatibility, unix.UnixRights(int(spare.Fd())), nil)
			time.Sleep(200 * time.Millisecond)
		},
	} {
		if err := nodeAgainstScriptedGate(t, NodeOptions{}, script); err == nil {
			t.Errorf("%s: the node accepted the gate", name)
		}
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
