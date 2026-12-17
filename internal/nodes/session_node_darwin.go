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
	watchTick           = 200 * time.Millisecond
	gateNodeStartEnv    = "TASKTO_GATE_NODE_START"
	gateNodeVersionEnv  = "TASKTO_GATE_NODE_VERSION"
)

var (
	errNodeEnded      = errors.New("the node in the person's session ended")
	errUpdateRunning  = errors.New("an update of the installed program is not finished")
	errSessionRefused = errors.New("the node's job is not the installed program")
)

type exitWatcher func(identity nodeIdentity, start func(int32) (string, error)) (<-chan struct{}, func(), error)

type sessionSupervisor struct {
	job      sessionJob
	binder   nodeBinder
	record   func() (daemonRecord, bool, error)
	watch    exitWatcher
	poll     func(context.Context, time.Duration)
	start    func(int32) (string, error)
	linkDir  string
	identity nodeIdentity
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

func (s *sessionSupervisor) refuseUpdate() error {
	rec, found, err := s.record()
	if err != nil {
		return err
	}
	if !found || rec.Updating != "" {
		return errUpdateRunning
	}
	return nil
}

func (s *sessionSupervisor) startNode(ctx context.Context, _, _ uint32, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
	if err := s.refuseUpdate(); err != nil {
		return nil, err
	}
	fds, err := socketpairCloseOnExec(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, fmt.Errorf("create supervisor socketpair: %w", err)
	}
	gateEnd, peer := os.NewFile(uintptr(fds[0]), "gate socket"), os.NewFile(uintptr(fds[1]), "gate socket peer")
	node, err := s.launch(ctx, gateEnd, peer, startGate)
	if err != nil {
		_ = gateEnd.Close()
		_ = peer.Close()
	}
	return node, err
}

func (s *sessionSupervisor) launch(ctx context.Context, gateEnd, peer *os.File, startGate func(*os.File, int) (gateIdentity, error)) (nodeChild, error) {
	state, err := s.job.start()
	if err != nil {
		return nil, err
	}
	identity, err := s.binder.bind(state)
	if err != nil {
		_ = s.job.stop()
		return nil, err
	}
	exited, stopWatch, err := s.watch(identity, s.start)
	if err != nil {
		_ = s.job.stop()
		return nil, err
	}
	s.identity = identity
	if err = ctx.Err(); err == nil {
		_, err = startGate(gateEnd, int(identity.PID))
	}
	if err != nil {
		stopWatch()
		_ = s.job.stop()
		return nil, err
	}
	return &sessionNode{job: s.job, exited: exited, stopWatch: stopWatch, peer: peer, unhook: context.AfterFunc(ctx, func() { _ = s.job.stop() })}, nil
}

type sessionNode struct {
	job       sessionJob
	exited    <-chan struct{}
	stopWatch func()
	peer      *os.File
	unhook    func() bool
	once      sync.Once
}

func (n *sessionNode) Kill() error { return n.job.stop() }

func (n *sessionNode) Wait() error {
	<-n.exited
	n.once.Do(func() {
		n.unhook()
		n.stopWatch()
		_ = n.peer.Close()
	})
	return errNodeEnded
}

func (s *sessionSupervisor) prepareGate(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, home string, socket *os.File, nodePID int) (*exec.Cmd, error) {
	if nodePID != int(s.identity.PID) {
		return nil, errSessionRefused
	}
	if err := prepareGateLinkDir(s.linkDir, gateUID, gateGID); err != nil {
		return nil, err
	}
	cmd, err := prepareGateChild(ctx, gateUID, gateGID, nodeUID, nodeGID, home, socket, nodePID)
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
