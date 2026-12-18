package winpipe

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
)

const (
	prefix      = `\\.\pipe\taskto-node-`
	controlName = prefix + "control"
	timeout     = 2 * time.Second
	instances   = 4
)

type address string

func (a address) Network() string { return "pipe" }
func (a address) String() string  { return string(a) }

type conn struct{ *os.File }

func (c *conn) LocalAddr() net.Addr  { return address("local") }
func (c *conn) RemoteAddr() net.Addr { return address("peer") }

type Listener struct {
	name    string
	client  *windows.SID
	control bool
	mu      sync.Mutex
	pipes   []windows.Handle
	rejects atomic.Uint32
	cancel  context.CancelFunc
}

func NewName() string { return prefix + rand.Text() }

func ValidName(name string) bool {
	id, ok := strings.CutPrefix(name, prefix)
	return ok && len(id) >= 26 && len(id) <= 64 && strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

func Listen(name string, client *windows.SID) (*Listener, error) {
	if !ValidName(name) {
		return nil, ErrPeer
	}
	gate, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || client == nil || client.Equals(gate.User.Sid) || client.IsWellKnown(windows.WinLocalSystemSid) {
		return nil, ErrPeer
	}
	return listen(name, client, false)
}

func Control() (*Listener, error) {
	sys, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	if user, err := windows.GetCurrentProcessToken().GetTokenUser(); err != nil || !user.User.Sid.Equals(sys) {
		return nil, ErrPeer
	}
	return listen(controlName, sys, true)
}

func listen(name string, sid *windows.SID, control bool) (*Listener, error) {
	sa, err := attributes(sid, control)
	if err != nil {
		return nil, err
	}
	l := &Listener{name: name, client: sid, control: control}
	mode := uint32(windows.PIPE_REJECT_REMOTE_CLIENTS)
	if control {
		mode |= windows.PIPE_TYPE_MESSAGE | windows.PIPE_READMODE_MESSAGE
	}
	for i := 0; i < instances; i++ {
		flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
		if i == 0 {
			flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
		}
		h, err := windows.CreateNamedPipe(windows.StringToUTF16Ptr(name), flags, mode, instances, 65536, 65536, 0, sa)
		if err != nil {
			l.Close()
			return nil, err
		}
		l.pipes = append(l.pipes, h)
	}
	return l, nil
}

func (l *Listener) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
	}
	for _, h := range l.pipes {
		_ = windows.CloseHandle(h)
	}
	l.pipes = nil
}

func (l *Listener) Rejected() uint32 { return l.rejects.Load() }

func overlapped(ctx context.Context, h windows.Handle, op func(*windows.Overlapped) error) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = windows.CloseHandle(event) }()
	ov := windows.Overlapped{HEvent: event}
	err = op(&ov)
	if errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		return 0, nil
	}
	if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = windows.CancelIoEx(h, &ov); close(cancelled) })
	var n uint32
	err = windows.GetOverlappedResult(h, &ov, &n, true)
	if !stop() {
		<-cancelled
	}
	return n, err
}

func (l *Listener) verify(ctx context.Context, h windows.Handle, node Identity) bool {
	var process windows.Handle
	if !l.control {
		var pid uint32
		if windows.GetNamedPipeClientProcessId(h, &pid) != nil {
			return false
		}
		var err error
		process, err = node.checkProcess(pid, false)
		if err != nil {
			return false
		}
		defer func() { _ = windows.CloseHandle(process) }()
	}
	var buf [1]byte
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	n, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ReadFile(h, buf[:], nil, ov) })
	if err != nil || n != 1 {
		return false
	}
	token, err := clientToken(h)
	if err != nil {
		return false
	}
	defer token.Close()
	if l.control {
		return privcheck.Administrator(token)
	}
	return node.matches(token) && privcheck.Ordinary(token) == nil && running(process)
}

func (l *Listener) Accept(ctx context.Context, node Identity) (net.Conn, error) {
	if !l.control && (node.SID == nil || !node.SID.Equals(l.client) || node.Session == 0 || node.Session == ^uint32(0)) {
		l.Close()
		return nil, ErrPeer
	}
	return l.accept(ctx, node)
}

func (l *Listener) accept(parent context.Context, node Identity) (net.Conn, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	l.mu.Lock()
	pipes := l.pipes
	l.pipes = nil
	if len(pipes) != 0 {
		l.cancel = cancel
	}
	l.mu.Unlock()
	if len(pipes) == 0 {
		return nil, net.ErrClosed
	}
	accepted := make(chan windows.Handle, 1)
	var workers sync.WaitGroup
	var won atomic.Bool
	for _, h := range pipes {
		workers.Go(func() {
			defer func() {
				if h != 0 {
					_ = windows.CloseHandle(h)
				}
			}()
			for ctx.Err() == nil {
				_, err := overlapped(ctx, h, func(ov *windows.Overlapped) error { return windows.ConnectNamedPipe(h, ov) })
				if err == nil && l.verify(ctx, h, node) {
					if won.CompareAndSwap(false, true) {
						accepted <- h
						h = 0
						cancel()
					}
					return
				}
				if ctx.Err() != nil {
					return
				}
				if l.rejects.Add(1) >= 32 {
					cancel()
					return
				}
				if windows.DisconnectNamedPipe(h) != nil {
					return
				}
			}
		})
	}
	workers.Wait()
	select {
	case h := <-accepted:
		c := &conn{os.NewFile(uintptr(h), l.name)}
		if parent.Err() == nil && c.SetWriteDeadline(time.Now().Add(timeout)) == nil {
			if _, err := c.Write([]byte{1}); err == nil && c.SetDeadline(time.Time{}) == nil {
				return c, nil
			}
		}
		_ = c.Close()
	default:
	}
	return nil, ErrPeer
}

func Dial(name string, server Identity) (net.Conn, error) {
	if !ValidName(name) && (name != controlName || server.SID == nil || !server.SID.IsWellKnown(windows.WinLocalSystemSid)) {
		return nil, ErrPeer
	}
	const access = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(name), access, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return nil, err
	}
	c := &conn{os.NewFile(uintptr(h), name)}
	var pid uint32
	if windows.GetNamedPipeServerProcessId(h, &pid) != nil {
		_ = c.Close()
		return nil, ErrPeer
	}
	process, err := server.checkProcess(pid, true)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if c.SetDeadline(time.Now().Add(timeout)) == nil {
		if _, err := c.Write([]byte{0}); err == nil {
			var ack [1]byte
			if _, err := io.ReadFull(c, ack[:]); err == nil && ack[0] == 1 && running(process) && c.SetDeadline(time.Time{}) == nil {
				return c, nil
			}
		}
	}
	_ = c.Close()
	return nil, ErrPeer
}
