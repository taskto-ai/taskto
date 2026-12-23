package nodes

import (
	"bytes"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const handshakeFixtureEnv = "TASKTO_HANDSHAKE_FIXTURE"

func runHandshakeFixture() {
	var b [1]byte
	if n, err := unix.Read(3, b[:]); err != nil || n != 1 || b[0] != nodeAuthByte {
		os.Exit(2)
	}
	switch behaviour := os.Getenv(handshakeFixtureEnv); behaviour {
	case "gate", "bad pin", "no pin", "bad frame", "trailing byte", "silence":
		if err := sendAuthByte(3, gateAuthByte, time.Now().Add(5*time.Second)); err != nil {
			os.Exit(3)
		}
		if behaviour == "silence" {
			if n, err := unix.Read(3, b[:]); err != nil || n != 0 {
				os.Exit(4)
			}
			os.Exit(0)
		}
		frame := make([]byte, len(nodeCompatibility))
		if _, err := io.ReadFull(&fdReader{3}, frame); err != nil || !bytes.Equal(frame, nodeCompatibility) {
			os.Exit(5)
		}
		reply := append([]byte{}, gateCompatibility...)
		switch behaviour {
		case "bad frame":
			reply[len(reply)-1]++
		case "trailing byte":
			reply = append(reply, 0)
		}
		if err := sendBytes(3, reply, time.Now().Add(5*time.Second)); err != nil {
			os.Exit(6)
		}
		n, err := unix.Read(3, b[:])
		accepted := behaviour == "gate" || behaviour == "bad pin" || behaviour == "no pin"
		switch {
		case accepted && (err != nil || n != 1 || b[0] != nodeAuthByte):
			os.Exit(7)
		case !accepted && n > 0:
			os.Exit(8)
		}
		pin := encodePinFrame(testAccount, testMark)
		switch behaviour {
		case "gate":
			if _, err := unix.Write(3, pin); err != nil {
				os.Exit(9)
			}
		case "bad pin":
			pin[0] ^= 1
			if _, err := unix.Write(3, pin); err != nil {
				os.Exit(9)
			}
		}
	case "reflect":
		if err := sendAuthByte(3, nodeAuthByte, time.Now().Add(5*time.Second)); err != nil {
			os.Exit(3)
		}
	}
	os.Exit(0)
}

type handshakeNode struct {
	socket, identity *os.File
	peer             int
	writer           *os.File
}

func newHandshakeNode(t *testing.T) handshakeNode {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetsockoptInt(pair[1], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	return handshakeNode{socket: os.NewFile(uintptr(pair[1]), "node socket"), identity: reader, peer: pair[0], writer: writer}
}

func testPID(pid int) int32 {
	return int32(pid & math.MaxInt32)
}

func testIdentity() (uint32, uint32) {
	return uint32(os.Getuid() & math.MaxInt32), uint32(os.Getgid() & math.MaxInt32)
}

func TestNodeHandshake(t *testing.T) {
	if os.Getenv(handshakeFixtureEnv) != "" {
		runHandshakeFixture()
	}
	if os.Getuid() == 0 || os.Getgid() == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	uid, gid := testIdentity()
	own := gateIdentity{PID: testPID(os.Getpid()), UID: uid + 1000, GID: gid + 1000}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, behaviour, want string
		edit                  func(*gateIdentity)
	}{
		{name: "matching gate", behaviour: "gate", want: "the link to the gate closed"},
		{name: "gate sends a bad pin", behaviour: "bad pin", want: "read the paired account: the gate sent a pairing pin the node cannot use"},
		{name: "gate sends no pin", behaviour: "no pin", want: "read the paired account: EOF"},
		{name: "wrong pid", behaviour: "silence", want: "gate identity mismatch", edit: func(id *gateIdentity) { id.PID++ }},
		{name: "wrong uid", behaviour: "silence", want: "gate identity mismatch", edit: func(id *gateIdentity) { id.UID++ }},
		{name: "wrong gid", behaviour: "silence", want: "gate identity mismatch", edit: func(id *gateIdentity) { id.GID++ }},
		{name: "gate sends a wrong frame", behaviour: "bad frame", want: "incompatible peer frame"},
		{name: "gate sends a byte after its frame", behaviour: "trailing byte", want: "unexpected data from the gate after its frame"},
		{name: "gate sends the node's byte", behaviour: "reflect", want: "invalid gate authentication message"},
		{name: "gate sends nothing", behaviour: "silent", want: "invalid gate authentication message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := newHandshakeNode(t)
			cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestNodeHandshake$")
			cmd.Env = append(os.Environ(), handshakeFixtureEnv+"="+tc.behaviour)
			cmd.ExtraFiles = []*os.File{os.NewFile(uintptr(node.peer), "gate socket")}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.ExtraFiles[0].Close()
			defer func() {
				if err := cmd.Wait(); err != nil {
					t.Errorf("gate fixture: %v", err)
				}
			}()
			id := gateIdentity{PID: testPID(cmd.Process.Pid), UID: uid, GID: gid}
			if tc.edit != nil {
				tc.edit(&id)
			}
			frame, err := id.encode()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := node.writer.Write(frame); err != nil {
				t.Fatal(err)
			}
			_ = node.writer.Close()
			err = runNodeHandshake(node.socket, node.identity, own, time.Now().Add(5*time.Second))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestNodeHandshakeSendsNothingUntilTheGateIdentityIsValid(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	own := gateIdentity{PID: testPID(os.Getpid()), UID: uid + 1000, GID: gid + 1000}
	good, err := gateIdentity{PID: 4242, UID: uid, GID: gid}.encode()
	if err != nil {
		t.Fatal(err)
	}
	same, err := gateIdentity{PID: 4242, UID: own.UID, GID: gid}.encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		frame []byte
		open  bool
		want  string
	}{
		{name: "short frame", frame: good[:len(good)-1], want: "unexpected EOF"},
		{name: "trailing byte", frame: append(append([]byte{}, good...), 0), want: "invalid gate identity frame"},
		{name: "wrong magic", frame: append([]byte{'x'}, good[1:]...), want: "invalid gate identity frame"},
		{name: "no frame", want: "unexpected EOF"},
		{name: "frame never ends", frame: good, open: true, want: "gate identity timed out"},
		{name: "same user as the node", frame: same, want: "gate identity is not distinct from the node"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := newHandshakeNode(t)
			defer unix.Close(node.peer)
			if _, err := node.writer.Write(tc.frame); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			if tc.open {
				deadline = time.Now().Add(150 * time.Millisecond)
			} else {
				_ = node.writer.Close()
			}
			err := runNodeHandshake(node.socket, node.identity, own, deadline)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
			var b [1]byte
			if n, err := unix.Read(node.peer, b[:]); err != nil || n != 0 {
				t.Fatalf("node spoke before the gate identity was valid: %d bytes, %v", n, err)
			}
		})
	}
}

func TestNodeHandshakeRefusesASocketWithoutCredentials(t *testing.T) {
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	node := newHandshakeNode(t)
	defer unix.Close(node.peer)
	if err := unix.SetsockoptInt(int(node.socket.Fd()), unix.SOL_SOCKET, unix.SO_PASSCRED, 0); err != nil {
		t.Fatal(err)
	}
	frame, err := gateIdentity{PID: 4242, UID: uid, GID: gid}.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := node.writer.Write(frame); err != nil {
		t.Fatal(err)
	}
	_ = node.writer.Close()
	own := gateIdentity{PID: testPID(os.Getpid()), UID: uid + 1000, GID: gid + 1000}
	if err := runNodeHandshake(node.socket, node.identity, own, time.Now().Add(time.Second)); err == nil || err.Error() != "gate credentials not enabled" {
		t.Fatalf("got %v", err)
	}
}

func TestNodeIdentityKeepsEveryUnsignedID(t *testing.T) {
	high := uint64(4000000000)
	got, err := identityOf(42, int(high), int(high+1))
	if err != nil || got != (gateIdentity{PID: 42, UID: 4000000000, GID: 4000000001}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	allOnes := uint64(math.MaxUint32)
	for _, tc := range [][3]int{{0, 1, 1}, {-1, 1, 1}, {1, 0, 1}, {1, 1, 0}, {1, int(allOnes), 1}} {
		if id, err := identityOf(tc[0], tc[1], tc[2]); err == nil {
			t.Errorf("accepted %v as %+v", tc, id)
		}
	}
}
