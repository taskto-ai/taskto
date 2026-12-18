package winpipe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/wintest"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func self(t *testing.T) Identity {
	t.Helper()
	id, err := Describe(windows.CurrentProcess(), windows.GetCurrentProcessToken())
	must(t, err)
	return id
}

func TestPinnedServer(t *testing.T) {
	id := self(t)
	name := NewName()
	if !ValidName(name) || ValidName(name+"\\nested") || ValidName(controlName) || ValidName("anything") {
		t.Fatal("bad name")
	}
	if l, err := Listen(name, id.SID); err == nil {
		l.Close()
		t.Fatal("gate and node are same account")
	}
	l, err := listen(name, id.SID, false)
	must(t, err)
	defer l.Close()
	if other, err := listen(name, id.SID, false); err == nil {
		other.Close()
		t.Fatal("second owner")
	}
	sys, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	must(t, err)
	for _, change := range []func(*Identity){func(i *Identity) { i.PID++ }, func(i *Identity) { i.Created.HighDateTime++ }, func(i *Identity) { i.Session++ }, func(i *Identity) { i.SID = sys }} {
		wrong := id
		change(&wrong)
		if c, err := Dial(name, wrong); c != nil || !errors.Is(err, ErrPeer) {
			t.Fatal("server was not checked", err)
		}
	}
}

func TestPipeClient(t *testing.T) {
	name := os.Getenv("TASKTO_TEST_PIPE")
	if name == "" {
		return
	}
	pid, err := strconv.ParseUint(os.Getenv("TASKTO_TEST_SERVER"), 10, 32)
	must(t, err)
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid&0xffffffff))
	must(t, err)
	defer func() { _ = windows.CloseHandle(process) }()
	gate, err := Describe(process, windows.GetCurrentProcessToken())
	must(t, err)
	var start [1]byte
	_, err = io.ReadFull(os.Stdin, start[:])
	must(t, err)
	c, err := Dial(name, gate)
	must(t, err)
	defer c.Close()
	must(t, c.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = c.Write([]byte("ping"))
	must(t, err)
	var reply [4]byte
	_, err = io.ReadFull(c, reply[:])
	must(t, err)
	if string(reply[:]) != "pong" {
		t.Fatal("bad reply")
	}
}

func serve(t *testing.T, l *Listener, node Identity) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		c, err := l.accept(ctx, node)
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			done <- err
			return
		}
		var request [4]byte
		if _, err := io.ReadFull(c, request[:]); err != nil || string(request[:]) != "ping" {
			done <- ErrPeer
			return
		}
		_, err = c.Write([]byte("pong"))
		done <- err
	}()
	return done
}

func denied(t *testing.T, l *Listener, idle bool) {
	t.Helper()
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(l.name), windows.FILE_READ_DATA|windows.FILE_WRITE_DATA|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	must(t, err)
	f := os.NewFile(uintptr(h), l.name)
	defer f.Close()
	must(t, f.SetDeadline(time.Now().Add(4*time.Second)))
	if !idle {
		_, _ = f.Write([]byte{0})
	}
	var b [1]byte
	if n, err := f.Read(b[:]); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected response %d %v", n, err)
	}
}

func TestSameAccountCannotReplaceChild(t *testing.T) {
	id := self(t)
	l, err := listen(NewName(), id.SID, false)
	must(t, err)
	defer l.Close()
	exe, err := os.Executable()
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPipeClient$")
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TASKTO_TEST_PIPE=" + l.name, fmt.Sprintf("TASKTO_TEST_SERVER=%d", id.PID)}
	if privcheck.Administrator(windows.GetCurrentProcessToken()) {
		cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(wintest.Filtered(t))}
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	start, err := cmd.StdinPipe()
	must(t, err)
	defer start.Close()
	must(t, cmd.Start())
	pid := cmd.Process.Pid
	if pid <= 0 || pid > 4294967295 {
		t.Fatal("bad process id")
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid&0xffffffff))
	must(t, err)
	defer func() { _ = windows.CloseHandle(process) }()
	child, err := Describe(process, windows.GetCurrentProcessToken())
	must(t, err)
	done := serve(t, l, child)
	denied(t, l, false)
	_, err = start.Write([]byte{1})
	must(t, err)
	must(t, cmd.Wait())
	must(t, <-done)
	if l.Rejected() != 1 {
		t.Fatal("wrong rejection count", l.Rejected())
	}
	if _, err := l.Accept(ctx, child); !errors.Is(err, net.ErrClosed) && !errors.Is(err, ErrPeer) {
		t.Fatal("accepted twice")
	}
}

func TestGateRejectsWrongIdentity(t *testing.T) {
	id := self(t)
	other, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	must(t, err)
	changes := []func(*Identity){func(i *Identity) { i.Created.LowDateTime++ }, func(i *Identity) { i.SID = other }, func(i *Identity) { i.Session++ }}
	if privcheck.Administrator(windows.GetCurrentProcessToken()) {
		changes = append(changes, func(*Identity) {})
	}
	for _, change := range changes {
		l, err := listen(NewName(), id.SID, false)
		must(t, err)
		node := id
		change(&node)
		done := serve(t, l, node)
		denied(t, l, false)
		l.Close()
		if !errors.Is(<-done, ErrPeer) {
			t.Fatal("accepted wrong peer")
		}
	}
}

func TestControlRequiresElevatedAdministrator(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("needs the elevated runner")
	}
	id := self(t)
	l, err := listen(NewName(), id.SID, true)
	must(t, err)
	defer l.Close()
	done := serve(t, l, Identity{})
	c, err := Dial(l.name, id)
	must(t, err)
	defer c.Close()
	must(t, c.SetDeadline(time.Now().Add(3*time.Second)))
	_, err = c.Write([]byte("ping"))
	must(t, err)
	var reply [4]byte
	_, err = io.ReadFull(c, reply[:])
	must(t, err)
	must(t, <-done)
}

func TestIdleClientDeadlineAndCancellation(t *testing.T) {
	id := self(t)
	l, err := listen(NewName(), id.SID, false)
	must(t, err)
	defer l.Close()
	done := serve(t, l, id)
	start := time.Now()
	denied(t, l, true)
	if time.Since(start) < timeout/2 {
		t.Fatal("expected a preface deadline")
	}
	l.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrPeer) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending connect not cancelled")
	}
}

func TestSessionZeroRefused(t *testing.T) {
	id := self(t)
	l, err := listen(NewName(), id.SID, false)
	must(t, err)
	defer l.Close()
	id.Session = 0
	if _, err := l.Accept(t.Context(), id); !errors.Is(err, ErrPeer) {
		t.Fatal("service session", err)
	}
}

func TestControlAnswersEveryProbeInARow(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("needs the elevated runner")
	}
	id := self(t)
	l, err := listen(NewName(), id.SID, true)
	must(t, err)
	defer l.Close()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- l.Serve(ctx, nil) }()
	for range 12 {
		c, err := Dial(l.name, id)
		must(t, err)
		must(t, c.Close())
	}
	stop()
	l.Close()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the control server did not stop")
	}
	if err := l.Serve(t.Context(), nil); err == nil {
		t.Fatal("served twice")
	}
}

func TestOnlyAControlListenerServes(t *testing.T) {
	id := self(t)
	l, err := listen(NewName(), id.SID, false)
	must(t, err)
	defer l.Close()
	if err := l.Serve(t.Context(), nil); !errors.Is(err, ErrPeer) {
		t.Fatal("a node pipe served", err)
	}
}

func TestControlHandlesOneRequestPerConnection(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("needs the elevated runner")
	}
	id := self(t)
	l, err := listen(NewName(), id.SID, true)
	must(t, err)
	defer l.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		_ = l.Serve(ctx, func(_ context.Context, request []byte) []byte { return append([]byte("re:"), request...) })
	}()
	for _, body := range []string{"one", "two", string(make([]byte, 3000))} {
		c, err := Dial(l.name, id)
		must(t, err)
		_, err = c.Write([]byte(body))
		must(t, err)
		got := make([]byte, 4096)
		n, err := c.Read(got)
		must(t, err)
		must(t, c.Close())
		if string(got[:n]) != "re:"+body {
			t.Fatalf("%q", got[:n])
		}
	}
}

func TestControlDropsARequestThatGetsNoReply(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("needs the elevated runner")
	}
	id := self(t)
	l, err := listen(NewName(), id.SID, true)
	must(t, err)
	defer l.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() { _ = l.Serve(ctx, func(context.Context, []byte) []byte { return nil }) }()
	c, err := Dial(l.name, id)
	must(t, err)
	_, err = c.Write([]byte("x"))
	must(t, err)
	must(t, c.SetReadDeadline(time.Now().Add(3*time.Second)))
	if n, err := c.Read(make([]byte, 16)); n != 0 || err == nil {
		t.Fatal("a reply came", n, err)
	}
	must(t, c.Close())
	c, err = Dial(l.name, id)
	must(t, err)
	must(t, c.Close())
}

func rawClient(t *testing.T, name string) *os.File {
	t.Helper()
	const access = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(name), access, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	must(t, err)
	return os.NewFile(uintptr(h), name)
}

func serveCounting(t *testing.T) (*Listener, Identity, *atomic.Int32) {
	t.Helper()
	id := self(t)
	l, err := listen(NewName(), id.SID, true)
	must(t, err)
	t.Cleanup(l.Close)
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	var handled atomic.Int32
	go func() {
		_ = l.Serve(ctx, func(context.Context, []byte) []byte { handled.Add(1); return []byte("ok") })
	}()
	return l, id, &handled
}

func TestControlRefusesAHandshakeAndRequestInOneMessage(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("needs the elevated runner")
	}
	l, id, handled := serveCounting(t)
	for _, message := range [][]byte{{0, 'S'}, append([]byte{0}, make([]byte, 100)...)} {
		c := rawClient(t, l.name)
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		_, err := c.Write(message)
		must(t, err)
		if n, err := c.Read(make([]byte, 16)); n != 0 && err == nil {
			t.Fatalf("answered a combined message with %d bytes", n)
		}
		must(t, c.Close())
	}
	c, err := Dial(l.name, id)
	must(t, err)
	must(t, c.Close())
	if handled.Load() != 0 {
		t.Fatal("a combined message reached the handler")
	}
}

func TestControlRefusesAnOversizedRequestAndStaysUsable(t *testing.T) {
	if !privcheck.Administrator(windows.GetCurrentProcessToken()) {
		t.Skip("needs the elevated runner")
	}
	l, id, handled := serveCounting(t)
	for _, size := range []int{requestLimit + 1, requestLimit * 2, 60000} {
		c, err := Dial(l.name, id)
		must(t, err)
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = c.Write(make([]byte, size))
		if n, err := c.Read(make([]byte, 16)); n != 0 && err == nil {
			t.Fatalf("answered %d bytes", size)
		}
		must(t, c.Close())
	}
	if handled.Load() != 0 {
		t.Fatal("an oversized message reached the handler")
	}
	c, err := Dial(l.name, id)
	must(t, err)
	_, err = c.Write([]byte("x"))
	must(t, err)
	got := make([]byte, 8)
	n, err := c.Read(got)
	must(t, err)
	must(t, c.Close())
	if string(got[:n]) != "ok" || handled.Load() != 1 {
		t.Fatalf("%q %d", got[:n], handled.Load())
	}
}
