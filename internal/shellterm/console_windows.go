package shellterm

import (
	"crypto/rand"
	"math"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/ptyio"
)

const pipePrefix = `\\.\pipe\taskto-terminal-`

type console struct {
	in, out *os.File

	mu     sync.Mutex
	handle windows.Handle
	gone   chan struct{}
}

func coord(size ptyio.Size) windows.Coord {
	return windows.Coord{X: int16(min(size.Cols, math.MaxInt16)), Y: int16(min(size.Rows, math.MaxInt16))}
}

func openConsole(owner *windows.SID, size ptyio.Size) (*console, error) {
	in, theirIn, err := pipePair(owner, windows.PIPE_ACCESS_DUPLEX, windows.GENERIC_READ)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(theirIn) }()
	out, theirOut, err := pipePair(owner, windows.PIPE_ACCESS_INBOUND, windows.GENERIC_WRITE)
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(theirOut) }()
	c := &console{in: in, out: out, gone: make(chan struct{})}
	if err := windows.CreatePseudoConsole(coord(size), theirIn, theirOut, 0, &c.handle); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func pipePair(owner *windows.SID, direction, theirs uint32) (*os.File, windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(pipePrefix + rand.Text())
	if err != nil {
		return nil, 0, err
	}
	sa, err := ownerOnly(owner, "GA")
	if err != nil {
		return nil, 0, err
	}
	const mode = windows.PIPE_TYPE_BYTE | windows.PIPE_REJECT_REMOTE_CLIENTS
	ours, err := windows.CreateNamedPipe(name, direction|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE, mode, 1, 2*ptyio.Chunk, 2*ptyio.Chunk, 0, sa)
	if err != nil {
		return nil, 0, err
	}
	peer, err := windows.CreateFile(name, theirs, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		_ = windows.CloseHandle(ours)
		return nil, 0, err
	}
	return os.NewFile(uintptr(ours), "terminal"), peer, nil
}

func ownerOnly(owner *windows.SID, rights string) (*windows.SecurityAttributes, error) {
	sid := owner.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;" + rights + ";;;" + sid + ")(A;;RC;;;OW)")
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(securityAttributesSize)
	return sa, nil
}

func (c *console) Read(b []byte) (int, error) { return c.out.Read(b) }

func (c *console) Write(b []byte) (int, error) { return c.in.Write(b) }

func (c *console) SetReadDeadline(at time.Time) error { return c.out.SetReadDeadline(at) }

func (c *console) SetWriteDeadline(at time.Time) error { return c.in.SetWriteDeadline(at) }

func (c *console) settle(ptyio.Size, time.Time, time.Time) {}

func (c *console) resize(size ptyio.Size) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handle == 0 {
		return ErrEnded
	}
	return windows.ResizePseudoConsole(c.handle, coord(size))
}

func (c *console) hangUp() {
	c.mu.Lock()
	handle := c.handle
	c.handle = 0
	c.mu.Unlock()
	if handle == 0 {
		return
	}
	go func() {
		windows.ClosePseudoConsole(handle)
		close(c.gone)
	}()
}

func (c *console) Close() error {
	c.hangUp()
	_ = c.in.Close()
	return c.out.Close()
}
