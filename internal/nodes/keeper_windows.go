package nodes

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

const (
	keeperLockName   = "keeper.lock"
	keeperEventName  = `Local\taskto-node-keeper-stop`
	keeperLogName    = "node.log"
	keeperOldLogName = "node.old.log"
	keeperLogLimit   = 256 << 10
	keeperStopWait   = 10 * time.Second
)

type keeperHost struct {
	state      *NodeState
	privileges func() error
	program    func() (string, error)
	args       []string
	event      string
	adopt      func() error
	first      time.Duration
	limit      time.Duration
	healthy    time.Duration
}

func productionKeeperHost(state *NodeState) keeperHost {
	return keeperHost{
		state:      state,
		privileges: func() error { return privcheck.Ordinary(windows.GetCurrentProcessToken()) },
		program: func() (string, error) {
			exe, err := os.Executable()
			if err != nil {
				return "", err
			}
			return filepath.Join(filepath.Dir(exe), userProgramName), nil
		},
		args:    []string{"node", "serve"},
		event:   keeperEventName,
		adopt:   winproc.EndChildrenWithThisProcess,
		first:   time.Second,
		limit:   30 * time.Second,
		healthy: time.Minute,
	}
}

func RunKeeper(state *NodeState) error {
	return runKeeper(context.Background(), productionKeeperHost(state))
}

func keeperEventAttributes(owner *windows.SID) (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + owner.String() + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func createKeeperEvent(name string, owner *windows.SID) (windows.Handle, error) {
	sa, err := keeperEventAttributes(owner)
	if err != nil {
		return 0, err
	}
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateEvent(sa, 1, 0, pointer)
	if handle == 0 {
		return 0, err
	}
	return handle, nil
}

func runKeeper(parent context.Context, h keeperHost) error {
	if err := h.privileges(); err != nil {
		return err
	}
	policy := h.state.policy()
	lock, err := policy.Lock(h.state.Path, keeperLockName)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := h.adopt(); err != nil {
		return err
	}
	event, err := createKeeperEvent(h.event, h.state.owner)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	var watching sync.WaitGroup
	defer func() {
		cancel()
		watching.Wait()
		_ = windows.CloseHandle(event)
	}()
	watching.Go(func() {
		for ctx.Err() == nil {
			if result, _ := windows.WaitForSingleObject(event, 100); result == windows.WAIT_OBJECT_0 {
				cancel()
			}
		}
	})
	logs := filepath.Join(h.state.Path, "logs")
	if err := policy.EnsureDir(logs); err != nil {
		return err
	}
	wait := h.first
	for ctx.Err() == nil {
		ran := h.runNode(ctx, logs)
		if ran >= h.healthy {
			wait = h.first
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, h.limit)
	}
	return nil
}

type cappedWriter struct {
	w    io.Writer
	left int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.left <= 0 {
		return len(p), nil
	}
	n := min(len(p), c.left)
	c.left -= n
	if _, err := c.w.Write(p[:n]); err != nil {
		return 0, err
	}
	return len(p), nil
}

func openKeeperLog(dir string) (*os.File, error) {
	path := filepath.Join(dir, keeperLogName)
	if info, err := os.Lstat(path); err == nil && info.Size() > keeperLogLimit {
		if err := os.Rename(path, filepath.Join(dir, keeperOldLogName)); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
}

func (h keeperHost) runNode(ctx context.Context, logs string) time.Duration {
	started := time.Now()
	program, err := h.program()
	if err != nil {
		return 0
	}
	log, err := openKeeperLog(logs)
	if err != nil {
		return 0
	}
	defer func() { _ = log.Close() }()
	root := os.Getenv("SystemRoot")
	cmd := exec.CommandContext(context.Background(), program, h.args...)
	cmd.Dir = h.state.Path
	cmd.Env = []string{"SystemRoot=" + root, "windir=" + root}
	cmd.Stdout = &cappedWriter{w: log, left: keeperLogLimit}
	cmd.Stderr = cmd.Stdout
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := winsec.WithProgram(program, h.state.owner, cmd.Start); err != nil {
		return 0
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-done
	}
	return time.Since(started)
}

func stopKeeper(h keeperHost) error {
	pointer, err := windows.UTF16PtrFromString(h.event)
	if err != nil {
		return err
	}
	event, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, pointer)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(event) }()
	if err := windows.SetEvent(event); err != nil {
		return err
	}
	deadline := time.Now().Add(keeperStopWait)
	for {
		lock, err := h.state.policy().Lock(h.state.Path, keeperLockName)
		if err == nil {
			return lock.Close()
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
		if time.Now().After(deadline) {
			return errKeeperStillRunning
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func keeperRunning(h keeperHost) bool {
	lock, err := h.state.policy().Lock(h.state.Path, keeperLockName)
	if err != nil {
		return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
	}
	_ = lock.Close()
	return false
}

var errKeeperStillRunning = errors.New("the keeper did not stop in time")
