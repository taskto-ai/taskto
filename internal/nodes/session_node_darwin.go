package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	sessionPollInterval = 5 * time.Second
	sessionPollFailures = 3
	watchTick           = 200 * time.Millisecond
	gateNodeStartEnv    = "TASKTO_GATE_NODE_START"
	gateNodeVersionEnv  = "TASKTO_GATE_NODE_VERSION"
)

var (
	errNodeEnded      = errors.New("the node in the person's session ended")
	errUpdateRunning  = errors.New("an update of the installed program is not finished")
	errSessionRefused = errors.New("the node's job is not the installed program")
	errSessionEnded   = errors.New("the person's session ended")
)

type exitWatcher func(identity nodeIdentity, start func(int32) (string, error)) (<-chan struct{}, func(), error)

type sessionSupervisor struct {
	job         nodeJob
	binder      nodeBinder
	record      func() (daemonRecord, bool, error)
	watch       exitWatcher
	poll        func(context.Context, time.Duration)
	start       func(int32) (string, error)
	verify      func() error
	prepareLink func() error
	child       gatePreparer
	ready       func(readinessRecord) error
	unready     func() error
	self        func() (nodeIdentity, error)
	identity    nodeIdentity
}

func (s *sessionSupervisor) waitForSession(ctx context.Context) error {
	for {
		there, err := s.job.exists()
		if err != nil {
			return err
		}
		if there {
			return nil
		}
		s.poll(ctx, sessionPollInterval)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

func (s *sessionSupervisor) watchSession(ctx context.Context, end func()) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		failures := 0
		for {
			s.poll(ctx, sessionPollInterval)
			if ctx.Err() != nil {
				return
			}
			there, err := s.job.exists()
			switch {
			case err == nil && there:
				failures = 0
				continue
			case err != nil:
				failures++
				if failures < sessionPollFailures {
					continue
				}
			}
			end()
			return
		}
	}()
	return func() { <-done }
}

func (s *sessionSupervisor) currentRecord() (daemonRecord, error) {
	rec, found, err := s.record()
	if err != nil {
		return daemonRecord{}, err
	}
	if !found || rec.Updating != "" || rec.CDHash == "" {
		return daemonRecord{}, errUpdateRunning
	}
	return rec, nil
}

func (s *sessionSupervisor) startNode(ctx context.Context, _, _ uint32, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
	rec, err := s.currentRecord()
	if err != nil {
		return nil, err
	}
	if err = s.prepareLink(); err != nil {
		return nil, err
	}
	fds, err := socketpairCloseOnExec(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, fmt.Errorf("create supervisor socketpair: %w", err)
	}
	gateEnd, peer := os.NewFile(uintptr(fds[0]), "gate socket"), os.NewFile(uintptr(fds[1]), "gate socket peer")
	node, err := s.launch(ctx, rec.CDHash, gateEnd, peer, startGate)
	if err != nil {
		_ = gateEnd.Close()
		_ = peer.Close()
	}
	return node, err
}

func (s *sessionSupervisor) recordReady(cdhash string, node nodeIdentity) error {
	daemon, err := s.self()
	if err != nil {
		return fmt.Errorf("read the supervisor's own identity: %w", err)
	}
	return s.ready(readinessRecord{CDHash: cdhash, Node: node, Daemon: daemon})
}

func (s *sessionSupervisor) launch(ctx context.Context, recorded string, gateEnd, peer *os.File, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
	stopWatch := func() {}
	teardown := func(err error) error {
		stopWatch()
		return errors.Join(err, s.unready(), s.job.stop())
	}
	if err := s.unready(); err != nil {
		return nil, teardown(err)
	}
	state, err := s.job.start(func() error {
		if err := s.verify(); err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, teardown(err)
	}
	identity, err := s.binder.bind(state, recorded)
	if err != nil {
		return nil, teardown(err)
	}
	if again, err := s.job.current(); err != nil || again != state {
		return nil, teardown(errors.Join(errNodeBinding, errors.New("the job changed while the process was read"), err))
	}
	exited, stopWatch, err := s.watch(identity, s.start)
	if err != nil {
		stopWatch = func() {}
		return nil, teardown(err)
	}
	s.identity = identity
	if err = ctx.Err(); err == nil {
		_, err = startGate(gateEnd, int(identity.PID))
	}
	if err == nil {
		err = s.recordReady(recorded, identity)
	}
	if err != nil {
		return nil, teardown(err)
	}
	stopCtx, cancel := context.WithCancel(context.Background())
	return &sessionNode{job: s.job, unready: s.unready, exited: exited, stopWatch: stopWatch, peer: peer, stopCtx: stopCtx, cancel: cancel}, nil
}

type sessionNode struct {
	job       nodeJob
	unready   func() error
	exited    <-chan struct{}
	stopWatch func()
	peer      *os.File
	stopCtx   context.Context
	cancel    context.CancelFunc
	released  sync.Once
}

func (n *sessionNode) Kill() error {
	return errors.Join(n.unready(), n.job.stopWithin(n.stopCtx))
}

func (n *sessionNode) Wait() error {
	select {
	case <-n.exited:
	case <-n.stopCtx.Done():
	}
	return errNodeEnded
}

func (n *sessionNode) Release() error {
	var err error
	n.released.Do(func() {
		n.cancel()
		n.stopWatch()
		_ = n.peer.Close()
		err = n.unready()
	})
	return err
}

func (s *sessionSupervisor) prepareGate(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, home string, socket *os.File, nodePID int) (*exec.Cmd, error) {
	if nodePID != int(s.identity.PID) {
		return nil, errSessionRefused
	}
	cmd, err := s.child(ctx, gateUID, gateGID, nodeUID, nodeGID, home, socket, nodePID)
	if err != nil {
		return nil, err
	}
	cmd.Env = append(cmd.Env, s.identity.env()...)
	return cmd, nil
}

func watchProcessExit(identity nodeIdentity, start func(int32) (string, error)) (<-chan struct{}, func(), error) {
	syscall.ForkLock.RLock()
	kq, err := unix.Kqueue()
	if err == nil {
		unix.CloseOnExec(kq)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, fmt.Errorf("watch the node: %w", err)
	}
	exited, stop := make(chan struct{}), make(chan struct{})
	event := unix.Kevent_t{Ident: uint64(identity.PID & math.MaxInt32), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	if _, err = unix.Kevent(kq, []unix.Kevent_t{event}, nil, nil); errors.Is(err, unix.ESRCH) {
		return alreadyExited(kq)
	} else if err != nil {
		_ = unix.Close(kq)
		return nil, nil, fmt.Errorf("watch the node: %w", err)
	}
	if current, err := start(identity.PID); err != nil || current != identity.Start {
		return alreadyExited(kq)
	}
	var once sync.Once
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = unix.Close(kq) }()
		out := make([]unix.Kevent_t, 1)
		tick := unix.NsecToTimespec(watchTick.Nanoseconds())
		for {
			select {
			case <-stop:
				return
			default:
			}
			if n, err := unix.Kevent(kq, nil, out, &tick); n > 0 || (err != nil && !errors.Is(err, unix.EINTR)) {
				close(exited)
				return
			}
		}
	}()
	return exited, func() {
		once.Do(func() { close(stop) })
		<-done
	}, nil
}

func alreadyExited(kq int) (<-chan struct{}, func(), error) {
	_ = unix.Close(kq)
	exited := make(chan struct{})
	close(exited)
	return exited, func() {}, nil
}
