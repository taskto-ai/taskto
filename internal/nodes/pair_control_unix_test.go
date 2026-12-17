//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func controlDir(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "tc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := filepath.Join(base, "ctl")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startControl(t *testing.T, dir string, owner uint32, submit pairSubmit) {
	t.Helper()
	listener, err := listenPairControl(dir, owner)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go servePairControl(ctx, listener, owner, submit)
}

func TestPairControlSocketIsPrivateToItsOwner(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	listener, err := listenPairControl(dir, owner)
	if err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Stat(filepath.Join(dir, pairControlSocket), &st); err != nil || st.Mode&07777 != 0600 || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		t.Fatalf("socket: %v %o", err, st.Mode)
	}
	_ = listener.Close()
	if _, err := listenPairControl(dir, owner+1); err == nil {
		t.Error("a directory of another owner was used")
	}
	if err := checkPairControlDir(dir, owner+1); err == nil {
		t.Error("the directory check accepted another owner")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := listenPairControl(dir, owner); err == nil {
		t.Error("an open directory was used")
	}
	if _, _, err := sendPairRequestAt(dir, owner, []byte("x")); err == nil {
		t.Error("the client trusted an open directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := listenPairControl(link, owner); err == nil {
		t.Error("a linked directory was used")
	}
	if _, err := listenPairControl("relative/dir", owner); err == nil {
		t.Error("a relative directory was used")
	}
}

func TestPairControlReplacesAStaleSocketAndRefusesAnythingElse(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	path := filepath.Join(dir, pairControlSocket)
	for range 2 {
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		listener.SetUnlinkOnClose(false)
		_ = listener.Close()
		fresh, err := listenPairControl(dir, owner)
		if err != nil {
			t.Fatalf("stale socket: %v", err)
		}
		_ = fresh.Close()
	}
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenPairControl(dir, owner); err == nil {
		t.Fatal("a regular file was removed")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "x" {
		t.Fatalf("file touched: %q %v", data, err)
	}
}

func TestPairControlAnswersOneRequestWithTheSubmitResult(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	var got []byte
	startControl(t, dir, owner, func(body []byte) (pairStatus, string) {
		got = body
		return pairPaired, "amber moon river"
	})
	status, phrase, err := sendPairRequestAt(dir, owner, []byte(`{"a":1}`))
	if err != nil || status != pairPaired || phrase != "amber moon river" || string(got) != `{"a":1}` {
		t.Fatalf("%v %q %v %q", status, phrase, err, got)
	}
}

func TestPairControlRefusesAPeerThatIsNotTheOwner(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	var calls atomic.Int32
	listener, err := listenPairControl(dir, owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlePairControl(conn, owner+1, time.Second, func([]byte) (pairStatus, string) { calls.Add(1); return pairPaired, "a b c" })
		}
	}()
	if _, _, err := sendPairRequestAt(dir, owner, []byte("x")); err == nil {
		t.Fatal("a peer of another uid was answered")
	}
	if calls.Load() != 0 {
		t.Fatal("the request reached the supervisor")
	}
	if _, _, err := sendPairRequestAt(dir, owner+1, []byte("x")); err == nil {
		t.Fatal("the client trusted a directory of another owner")
	}
}

func TestPairControlBoundsWhatItReads(t *testing.T) {
	owner := ownerUID()
	var calls atomic.Int32
	submit := func([]byte) (pairStatus, string) { calls.Add(1); return pairPaired, "a b c" }
	frame := func(body string) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(len(body)&0xffff)), body...)
	}
	for name, tc := range map[string]struct {
		data     []byte
		closeEnd bool
	}{
		"oversized length": {binary.BigEndian.AppendUint32(nil, pairRequestLimit+1), true},
		"zero length":      {frame("")[:4], true},
		"trailing byte":    {append(frame("x"), 'y'), true},
		"second frame":     {append(frame("x"), frame("y")...), true},
		"short body":       {append(binary.BigEndian.AppendUint32(nil, 10), 'a'), true},
		"never finishes":   {frame("x"), false},
	} {
		t.Run(name, func(t *testing.T) {
			calls.Store(0)
			client, server := net.Pipe()
			_ = client.Close()
			_ = server.Close()
			dir := controlDir(t)
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			done := make(chan struct{})
			go func() {
				conn, err := listener.Accept()
				if err == nil {
					handlePairControl(conn, owner, 200*time.Millisecond, submit)
				}
				close(done)
			}()
			conn, err := net.Dial("unix", filepath.Join(dir, "s"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, _ = conn.Write(tc.data)
			if tc.closeEnd {
				_ = conn.(*net.UnixConn).CloseWrite()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the handler did not finish")
			}
			if calls.Load() != 0 {
				t.Fatal("a refused request reached the supervisor")
			}
			var reply [1]byte
			if n, _ := conn.Read(reply[:]); n != 0 {
				t.Fatal("a refused request was answered")
			}
		})
	}
}

func TestPairControlAnswersFailureForAnUnencodableReply(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	startControl(t, dir, owner, func([]byte) (pairStatus, string) { return pairPaired, "one two" })
	status, phrase, err := sendPairRequestAt(dir, owner, []byte("x"))
	if err != nil || status != pairFailed || phrase != "" {
		t.Fatalf("%v %q %v", status, phrase, err)
	}
}

func TestPairNeedsRootAndAValidRequest(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("runs as root")
	}
	if err := Pair("https://taskto.example", testPairCode(), "laptop", func(string) {}); err == nil || !bytes.Contains([]byte(err.Error()), []byte("root")) {
		t.Fatalf("%v", err)
	}
}

func TestPairControlHasOneLiveOwnerAndAReleasedSocketCanBeTakenAgain(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	first, err := listenPairControl(dir, owner)
	if err != nil {
		t.Fatal(err)
	}
	go servePairControl(t.Context(), first, owner, func([]byte) (pairStatus, string) { return pairRefused, "" })
	if _, err := listenPairControl(dir, owner); err == nil {
		t.Fatal("a second supervisor took over a live socket")
	}
	if status, _, err := sendPairRequestAt(dir, owner, []byte("x")); err != nil || status != pairRefused {
		t.Fatalf("the live socket stopped answering its owner: %v %v", status, err)
	}
	_ = first.Close()
	second, err := listenPairControl(dir, owner)
	if err != nil {
		t.Fatalf("after the first closed: %v", err)
	}
	_ = second.Close()
}

func TestPairClientRefusesAListenerOfAnotherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to own a directory as another user")
	}
	dir := controlDir(t)
	if err := os.Chown(dir, 1000, 1000); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	listener, err := net.Listen("unix", filepath.Join(dir, pairControlSocket))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var b [1]byte
			if n, _ := conn.Read(b[:]); n > 0 {
				calls.Add(1)
			}
			_ = conn.Close()
		}
	}()
	if _, _, err := sendPairRequestAt(dir, 1000, []byte("the code")); err == nil {
		t.Fatal("the client trusted a listener of another user")
	}
	if calls.Load() != 0 {
		t.Fatal("the code was sent to the listener")
	}
}

func ownerUID() uint32 { return uint32(int64(os.Getuid()) & math.MaxUint32) }

func TestPairControlKeepsALiveSocketOfTheSameOwner(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	path := filepath.Join(dir, pairControlSocket)
	live, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	if _, err := listenPairControl(dir, owner); err == nil {
		t.Fatal("a live socket of the same owner was replaced")
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("the live socket was removed: %v", err)
	}
	_ = conn.Close()
}

func TestPairControlNeverReplacesASocketOfAnotherOwner(t *testing.T) {
	dir := controlDir(t)
	path := filepath.Join(dir, pairControlSocket)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	if _, err := listenOwnedPairControl(dir, ownerUID()+1); err == nil {
		t.Fatal("a socket of another owner was replaced")
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatalf("the socket of another owner was removed: %v", err)
	}
}

func TestPairControlDirectoryMustBeADirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ctl")
	if err := os.WriteFile(file, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkPairControlDir(file, ownerUID()); err == nil {
		t.Fatal("a regular file passed as the control directory")
	}
}

func TestPairClientRefusesAReplyWithTrailingBytes(t *testing.T) {
	dir := controlDir(t)
	reply, err := encodePairReply(pairPaired, "amber moon river")
	if err != nil {
		t.Fatal(err)
	}
	serveRaw(t, dir, append(reply, 'x'))
	status, phrase, err := sendPairRequestAt(dir, ownerUID(), []byte("x"))
	if err == nil || phrase != "" || status != 0 {
		t.Fatalf("%v %q %v", status, phrase, err)
	}
	if !errors.Is(err, errPairOutcomeUnknown) {
		t.Fatalf("a request that was sent must say its outcome is unknown: %v", err)
	}
}

func TestPairTellsTheRecoveryStepsWhenTheReplyIsLost(t *testing.T) {
	owner := ownerUID()
	dir := controlDir(t)
	serveRaw(t, dir, nil)
	err := pairAt(dir, owner, "https://taskto.example", testPairCode(), "laptop", func(string) {})
	if err == nil || err.Error() != pairOutcomeUnknownText {
		t.Fatalf("%v", err)
	}
	missing := controlDir(t)
	if err := pairAt(missing, owner, "https://taskto.example", testPairCode(), "laptop", func(string) {}); err == nil || err.Error() == pairOutcomeUnknownText {
		t.Fatalf("a request that was never sent must not tell the recovery steps: %v", err)
	}
}

func serveRaw(t *testing.T, dir string, reply []byte) {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(dir, pairControlSocket))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, conn)
			_, _ = conn.Write(reply)
			_ = conn.Close()
		}
	}()
}

func TestPairControlKeepsALiveSocketThatIsNotAStreamListener(t *testing.T) {
	dir := controlDir(t)
	path := filepath.Join(dir, pairControlSocket)
	live, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Close() }()
	if _, err := listenPairControl(dir, ownerUID()); err == nil {
		t.Fatal("a live socket of another kind was replaced")
	}
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatalf("the live socket was removed: %v", err)
	}
}
