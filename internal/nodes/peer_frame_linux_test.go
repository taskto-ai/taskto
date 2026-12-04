package nodes

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const frameFixtureEnv = "TASKTO_FRAME_FIXTURE"
const framePayloadEnv = "TASKTO_FRAME_PAYLOAD"

func TestFrameFixtureChild(t *testing.T) {
	switch os.Getenv(frameFixtureEnv) {
	case "write":
		payload, err := hex.DecodeString(os.Getenv(framePayloadEnv))
		if err != nil || sendBytes(3, payload, time.Now().Add(5*time.Second)) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

func frameIdentity(t *testing.T) (int32, uint32, uint32) {
	t.Helper()
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	return testPID(os.Getpid()), uid, gid
}

func receiveInBackground(gate int, pid int32, uid, gid uint32, deadline time.Time) chan error {
	done := make(chan error, 1)
	go func() { done <- receiveFrame("node", gate, nodeCompatibility, pid, uid, gid, deadline) }()
	return done
}

func awaitFrame(t *testing.T, done chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("receive did not end")
		return nil
	}
}

func TestReceiveFrameChecksTheCredentialsOfEveryChunk(t *testing.T) {
	pid, uid, gid := frameIdentity(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*int32, *uint32, *uint32)
		send func(t *testing.T, node int)
		want string
	}{
		{name: "one chunk", send: func(t *testing.T, node int) { mustSend(t, node, nodeCompatibility) }},
		{name: "two chunks", send: func(t *testing.T, node int) {
			mustSend(t, node, nodeCompatibility[:5])
			time.Sleep(50 * time.Millisecond)
			mustSend(t, node, nodeCompatibility[5:])
		}},
		{name: "wrong pid", edit: func(p *int32, _, _ *uint32) { *p++ }, send: func(t *testing.T, node int) { mustSend(t, node, nodeCompatibility) }, want: "node identity mismatch"},
		{name: "wrong uid", edit: func(_ *int32, u, _ *uint32) { *u++ }, send: func(t *testing.T, node int) { mustSend(t, node, nodeCompatibility) }, want: "node identity mismatch"},
		{name: "wrong gid", edit: func(_ *int32, _, g *uint32) { *g++ }, send: func(t *testing.T, node int) { mustSend(t, node, nodeCompatibility) }, want: "node identity mismatch"},
		{name: "a later chunk from another process", send: func(t *testing.T, node int) {
			mustSend(t, node, nodeCompatibility[:5])
			time.Sleep(50 * time.Millisecond)
			dup, err := unix.Dup(node)
			if err != nil {
				t.Fatal(err)
			}
			peer := os.NewFile(uintptr(dup), "peer")
			defer peer.Close()
			cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestFrameFixtureChild$")
			cmd.Env = append(os.Environ(), frameFixtureEnv+"=write", framePayloadEnv+"="+hex.EncodeToString(nodeCompatibility[5:]))
			cmd.ExtraFiles = []*os.File{peer}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("fixture: %s %v", out, err)
			}
		}, want: "node identity mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, node := newExchangePair(t, true)
			wantPID, wantUID, wantGID := pid, uid, gid
			if tc.edit != nil {
				tc.edit(&wantPID, &wantUID, &wantGID)
			}
			done := receiveInBackground(gate, wantPID, wantUID, wantGID, time.Now().Add(4*time.Second))
			tc.send(t, node)
			err := awaitFrame(t, done)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func mustSend(t *testing.T, fd int, data []byte) {
	t.Helper()
	if err := sendBytes(fd, data, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestReceiveFrameRefusals(t *testing.T) {
	pid, uid, gid := frameIdentity(t)
	wrongMarker := append([]byte{}, nodeCompatibility...)
	wrongMarker[0] = 'x'
	wrongVersion := append([]byte{}, nodeCompatibility...)
	wrongVersion[len(wrongVersion)-1]++
	for _, tc := range []struct {
		name       string
		passcred   bool
		send       []byte
		closeAfter bool
		wait       time.Duration
		want       string
	}{
		{name: "wrong marker", passcred: true, send: wrongMarker, want: "incompatible peer frame"},
		{name: "wrong version", passcred: true, send: wrongVersion, want: "incompatible peer frame"},
		{name: "closed early", passcred: true, send: nodeCompatibility[:5], closeAfter: true, want: "node closed before completing its frame: unexpected EOF"},
		{name: "byte after the frame", passcred: true, send: append(append([]byte{}, nodeCompatibility...), 0), want: "unexpected data from the node after its frame"},
		{name: "never completes", passcred: true, send: nodeCompatibility[:5], wait: 150 * time.Millisecond, want: "node compatibility timed out"},
		{name: "credentials off", send: nodeCompatibility, want: "node credentials not enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, node := newExchangePair(t, tc.passcred)
			wait := 4 * time.Second
			if tc.wait > 0 {
				wait = tc.wait
			}
			done := receiveInBackground(gate, pid, uid, gid, time.Now().Add(wait))
			mustSend(t, node, tc.send)
			if tc.closeAfter {
				_ = unix.Close(node)
			}
			if err := awaitFrame(t, done); err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestReceiveFrameClosesDescriptorsItIsSent(t *testing.T) {
	pid, uid, gid := frameIdentity(t)
	for _, tc := range []struct {
		name   string
		copies int
		want   string
	}{
		{name: "one descriptor", copies: 1, want: "missing or invalid node credentials"},
		{name: "more than the buffer holds", copies: frameRightsRoom + 4, want: "invalid node compatibility message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, node := newExchangePair(t, true)
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			fds := make([]int, tc.copies)
			for i := range fds {
				fds[i] = int(reader.Fd())
			}
			if err := unix.Sendmsg(node, nodeCompatibility, unix.UnixRights(fds...), nil, 0); err != nil {
				t.Fatal(err)
			}
			before := openDescriptors(t)
			err = receiveFrame("node", gate, nodeCompatibility, pid, uid, gid, time.Now().Add(4*time.Second))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if after := openDescriptors(t); after != before {
				t.Fatalf("receiving left %d descriptors open", after-before)
			}
		})
	}
}

func TestReceiveFrameRefusesAFrameCompletedAfterTheDeadline(t *testing.T) {
	pid, uid, gid := frameIdentity(t)
	gate, node := newExchangePair(t, true)
	mustSend(t, node, nodeCompatibility)
	deadline := time.Now().Add(time.Hour)
	calls := 0
	clock := func() time.Time {
		calls++
		if calls == 1 {
			return deadline.Add(-time.Minute)
		}
		return deadline.Add(time.Second)
	}
	err := receiveFrameAt("node", gate, nodeCompatibility, pid, uid, gid, deadline, clock)
	if err == nil || err.Error() != "node compatibility timed out" {
		t.Fatalf("got %v", err)
	}
}

func startSleepingChild(t *testing.T) *exec.Cmd {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestFrameFixtureChild$")
	cmd.Env = append(os.Environ(), frameFixtureEnv+"=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func workerThread(t *testing.T, pid int) int {
	t.Helper()
	for range 100 {
		entries, err := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if tid, err := strconv.Atoi(entry.Name()); err == nil && tid != pid {
				return tid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the child never started a second thread")
	return 0
}

func traceThread(t *testing.T, pid, tid int) {
	t.Helper()
	ready := make(chan error, 1)
	release := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer close(stopped)
		if err := unix.PtraceSeize(tid); err != nil {
			ready <- err
			return
		}
		ready <- nil
		<-release
		_ = unix.Kill(pid, unix.SIGKILL)
		for range 100 {
			var status unix.WaitStatus
			if _, err := unix.Wait4(tid, &status, unix.WALL, nil); err == unix.EINTR {
				continue
			} else if err != nil || status.Exited() || status.Signaled() {
				break
			}
		}
	}()
	t.Cleanup(func() { close(release); <-stopped })
	if err := <-ready; err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			t.Skipf("ptrace is not permitted here: %v", err)
		}
		t.Fatal(err)
	}
}

func TestNodeThreadsUntraced(t *testing.T) {
	if err := checkNodeThreadsUntraced(testPID(os.Getpid()), time.Time{}); err != nil {
		t.Fatalf("own process: %v", err)
	}
	for _, pid := range []int32{0, -1, 1<<31 - 1} {
		if err := checkNodeThreadsUntraced(pid, time.Time{}); !errors.Is(err, ErrNodeNotProtected) {
			t.Errorf("pid %d: %v", pid, err)
		}
	}
	child := startSleepingChild(t)
	if err := checkNodeThreadsUntraced(testPID(child.Process.Pid), time.Time{}); err != nil {
		t.Fatalf("untraced child: %v", err)
	}
	traceThread(t, child.Process.Pid, workerThread(t, child.Process.Pid))
	if err := checkNodeThreadsUntraced(testPID(child.Process.Pid), time.Time{}); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("traced worker thread: %v", err)
	}
}

func TestGateTakesNoByteFromATracedNode(t *testing.T) {
	_, uid, gid := frameIdentity(t)
	traced := startSleepingChild(t)
	traceThread(t, traced.Process.Pid, workerThread(t, traced.Process.Pid))
	clean := startSleepingChild(t)
	for _, tc := range []struct {
		name     string
		child    *exec.Cmd
		consumed bool
	}{
		{name: "traced worker thread", child: traced},
		{name: "untraced", child: clean, consumed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, node := newExchangePair(t, true)
			mustSend(t, node, []byte{nodeAuthByte})
			metadata := gateMetadata{supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}, NodePID: testPID(tc.child.Process.Pid)}
			err := runGateExchange(gate, metadata, time.Now().Add(2*time.Second), checkNodeThreadsUntraced)
			if tc.consumed {
				if err == nil || errors.Is(err, ErrNodeNotProtected) {
					t.Fatalf("got %v", err)
				}
			} else if !errors.Is(err, ErrNodeNotProtected) {
				t.Fatalf("got %v", err)
			}
			var b [1]byte
			n, _, peekErr := unix.Recvfrom(gate, b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT)
			if tc.consumed && !errors.Is(peekErr, unix.EAGAIN) || !tc.consumed && (peekErr != nil || n != 1) {
				t.Fatalf("the node's byte: %d bytes left, %v", n, peekErr)
			}
			if n, _, err := unix.Recvfrom(node, b[:], unix.MSG_DONTWAIT); !errors.Is(err, unix.EAGAIN) {
				t.Fatalf("the gate sent %d bytes", n)
			}
		})
	}
}

func TestTheGateScanSharesItsDeadline(t *testing.T) {
	_, uid, gid := frameIdentity(t)
	gate, node := newExchangePair(t, true)
	mustSend(t, node, []byte{nodeAuthByte})
	metadata := gateMetadata{supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}, NodePID: testPID(os.Getpid())}
	slow := func(int32, time.Time) error { time.Sleep(200 * time.Millisecond); return nil }
	err := runGateExchange(gate, metadata, time.Now().Add(100*time.Millisecond), slow)
	if err == nil || err.Error() != "node authentication timed out" {
		t.Fatalf("got %v", err)
	}
	var b [1]byte
	if n, _, err := unix.Recvfrom(gate, b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT); err != nil || n != 1 {
		t.Fatalf("the node's byte was taken after the deadline: %d, %v", n, err)
	}
}

func TestThreadScanStopsAtItsDeadline(t *testing.T) {
	self := testPID(os.Getpid())
	if err := checkNodeThreadsUntraced(self, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("before the deadline: %v", err)
	}
	if err := checkNodeThreadsUntraced(self, time.Now().Add(-time.Millisecond)); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("after the deadline: %v", err)
	}
}

type scanTrace struct {
	directoryOpened bool
	listed          bool
	statusOpened    []string
}

func watchScan(t *testing.T, taskDir string, tids ...string) func() scanTrace {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	paths := map[int]string{}
	watch := func(label, path string, mask uint32) {
		wd, err := unix.InotifyAddWatch(fd, path, mask)
		if err != nil {
			t.Fatal(err)
		}
		paths[wd] = label
	}
	watch(".", taskDir, unix.IN_OPEN|unix.IN_ACCESS)
	for _, tid := range tids {
		watch(tid, filepath.Join(taskDir, tid), unix.IN_OPEN)
	}
	return func() scanTrace {
		var trace scanTrace
		buf := make([]byte, 64<<10)
		n, err := unix.Read(fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			return trace
		}
		if err != nil {
			t.Fatal(err)
		}
		for off := 0; off < n; {
			var header struct {
				Wd     int32
				Mask   uint32
				Cookie uint32
				Len    uint32
			}
			if err := binary.Read(bytes.NewReader(buf[off:n]), binary.NativeEndian, &header); err != nil {
				t.Fatal(err)
			}
			wd, mask, size := int(header.Wd), header.Mask, int(header.Len)
			name := string(bytes.TrimRight(buf[off+16:off+16+size], "\x00"))
			off += 16 + size
			switch {
			case paths[wd] == "." && name == "" && mask&unix.IN_ACCESS != 0:
				trace.listed = true
			case paths[wd] == "." && name == "" && mask&unix.IN_OPEN != 0:
				trace.directoryOpened = true
			case name == "status" && mask&unix.IN_OPEN != 0:
				trace.statusOpened = append(trace.statusOpened, paths[wd])
			}
		}
		return trace
	}
}

func TestThreadScanChecksItsDeadlineBeforeAndBetweenItsSteps(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")
	if err := checkTaskTracers(absent, time.Now().Add(-time.Millisecond), time.Now); err == nil || !strings.Contains(err.Error(), "passed its deadline") {
		t.Fatalf("an expired scan opened the thread directory: %v", err)
	}
	taskDir := t.TempDir()
	tids := []string{"100", "101"}
	for _, tid := range tids {
		if err := os.Mkdir(filepath.Join(taskDir, tid), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(taskDir, tid, "status"), []byte("TracerPid:\t0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Now()
	deadline := base.Add(time.Minute)
	for _, tc := range []struct {
		name         string
		expiresAfter int
		listed       bool
		statusOpened []string
		want         string
	}{
		{"before the directory is opened", 0, false, nil, "passed its deadline"},
		{"between the open and the listing", 1, false, nil, "passed its deadline"},
		{"before the first thread", 2, true, nil, "passed its deadline"},
		{"between two threads", 3, true, []string{"100"}, "passed its deadline"},
		{"never", 4, true, []string{"100", "101"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := watchScan(t, taskDir, tids...)
			calls := 0
			now := func() time.Time {
				calls++
				if calls > tc.expiresAfter {
					return deadline.Add(time.Second)
				}
				return base
			}
			err := checkTaskTracers(taskDir, deadline, now)
			if tc.want == "" {
				if err != nil || calls != 4 {
					t.Fatalf("got %v after %d clock reads", err, calls)
				}
			} else if !errors.Is(err, ErrNodeNotProtected) || !strings.Contains(err.Error(), tc.want) || calls != tc.expiresAfter+1 {
				t.Fatalf("got %v after %d clock reads", err, calls)
			}
			got := trace()
			if tc.expiresAfter == 0 && got.directoryOpened {
				t.Fatal("the expired scan opened the thread directory")
			}
			if got.listed != tc.listed {
				t.Fatalf("the thread directory was listed: %v, want %v", got.listed, tc.listed)
			}
			if !slices.Equal(got.statusOpened, tc.statusOpened) {
				t.Fatalf("status files opened %v, want %v", got.statusOpened, tc.statusOpened)
			}
		})
	}
}

func TestGateGivesTheScanItsDeadline(t *testing.T) {
	_, uid, gid := frameIdentity(t)
	gate, node := newExchangePair(t, true)
	mustSend(t, node, []byte{nodeAuthByte})
	metadata := gateMetadata{supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}, NodePID: testPID(os.Getpid())}
	deadline := time.Now().Add(time.Minute)
	var got time.Time
	stop := errors.New("scan stopped")
	err := runGateExchange(gate, metadata, deadline, func(_ int32, d time.Time) error { got = d; return stop })
	if !errors.Is(err, stop) || !got.Equal(deadline) {
		t.Fatalf("got %v, scan deadline %v, want %v", err, got, deadline)
	}
}

func TestTheProductionGateExchangeScansTheNode(t *testing.T) {
	_, uid, gid := frameIdentity(t)
	traced := startSleepingChild(t)
	traceThread(t, traced.Process.Pid, workerThread(t, traced.Process.Pid))
	gate, node := newExchangePair(t, true)
	mustSend(t, node, []byte{nodeAuthByte})
	metadata := gateMetadata{supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}, NodePID: testPID(traced.Process.Pid)}
	if err := productionGateExchange(gate, metadata, time.Now().Add(2*time.Second)); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
	var b [1]byte
	if n, _, err := unix.Recvfrom(gate, b[:], unix.MSG_PEEK|unix.MSG_DONTWAIT); err != nil || n != 1 {
		t.Fatalf("the node's byte: %d bytes left, %v", n, err)
	}
	if n, _, err := unix.Recvfrom(node, b[:], unix.MSG_DONTWAIT); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("the gate sent %d bytes", n)
	}
}

func TestGateDeadlineStartsBeforeItsChecks(t *testing.T) {
	start := time.Now()
	var got time.Time
	verify := func() (*os.File, gateMetadata, error) {
		time.Sleep(300 * time.Millisecond)
		file, err := os.Open("/dev/null")
		return file, gateMetadata{}, err
	}
	exchange := func(_ int, _ gateMetadata, deadline time.Time) error { got = deadline; return nil }
	serve := func(file *os.File, _ gateMetadata) error { return file.Close() }
	if err := gateEntryFrom(start, verify, exchange, serve); err != nil {
		t.Fatalf("got %v", err)
	}
	if want := start.Add(gateExchangeTimeout); !got.Equal(want) {
		t.Fatalf("deadline %v, want %v", got, want)
	}
}

func TestGateRefusesABadCompatibilityFrameAndSendsNothing(t *testing.T) {
	pid, uid, gid := frameIdentity(t)
	wrong := append([]byte{}, nodeCompatibility...)
	wrong[len(wrong)-1]++
	for _, tc := range []struct {
		name, want string
		frame      []byte
	}{
		{"wrong frame", "incompatible peer frame", wrong},
		{"byte after the frame", "unexpected data from the node after its frame", append(append([]byte{}, nodeCompatibility...), 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate, node := newExchangePair(t, true)
			metadata := gateMetadata{supervisorMetadata: supervisorMetadata{NodeUID: uid, NodeGID: gid}, NodePID: pid}
			done := make(chan error, 1)
			go func() { done <- runGateExchange(gate, metadata, time.Now().Add(5*time.Second), untracedNode) }()
			mustSend(t, node, []byte{nodeAuthByte})
			var b [1]byte
			if n, err := unix.Read(node, b[:]); err != nil || n != 1 || b[0] != gateAuthByte {
				t.Fatalf("gate byte: %d, %v", n, err)
			}
			mustSend(t, node, tc.frame)
			if err := awaitFrame(t, done); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if n, _, err := unix.Recvfrom(node, b[:], unix.MSG_DONTWAIT); !errors.Is(err, unix.EAGAIN) {
				t.Fatalf("the gate replied after refusing: %d bytes, %v", n, err)
			}
		})
	}
}

func TestSendBytesDeliversWhatDoesNotFitInOneWrite(t *testing.T) {
	gate, node := newExchangePair(t, true)
	if err := unix.SetsockoptInt(node, unix.SOL_SOCKET, unix.SO_SNDBUF, 4096); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetsockoptTimeval(gate, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 5}); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	sent := make(chan error, 1)
	go func() { sent <- sendBytes(node, payload, time.Now().Add(10*time.Second)) }()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(&fdReader{gate}, got); err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("the bytes that arrived are not the bytes that were sent")
	}
}
