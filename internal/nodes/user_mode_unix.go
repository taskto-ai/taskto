//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	serveLockName = "serve.lock"
	nodeLogName   = "node.log"
	nodeLogLimit  = 1 << 20
	nodeLogKeep   = 256 << 10
)

const userRecovery = "run taskto node unpair, then pair again"

var errServeRunning = errors.New("a taskto node is already running for this account (taskto node serve, or the protected install): stop it first")

var errUserModeProtected = errors.New("this computer has a protected install of the node: remove it with sudo taskto node uninstall first")

const userInstall = "user"

type userHost struct {
	state      *NodeState
	marker     string
	privileges func() error
	endpoint   tunnelEndpoint
	report     func(string)
	updater    func(quiesce func() (func(), bool)) *nodeUpdater
}

func productionUserHost(state *NodeState) userHost {
	return userHost{
		state:      state,
		marker:     filepath.Dir(supervisorMetadataPath),
		privileges: checkNodePrivileges,
		endpoint:   productionTunnelEndpoint(),
		report:     func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) },
		updater: func(quiesce func() (func(), bool)) *nodeUpdater {
			return productionNodeUpdater(state, func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) }, quiesce)
		},
	}
}

func (h userHost) admit() (*os.File, error) {
	if err := h.privileges(); err != nil {
		return nil, err
	}
	if err := refuseProtectedInstall(h.marker); err != nil {
		return nil, err
	}
	if err := refuseSharedACL(h.state.Path); err != nil {
		return nil, err
	}
	return h.state.Root.Open(".")
}

func lockServe(dir *os.File) (func(), error) {
	return lockNamed(dir, serveLockName, errServeRunning)
}

func lockNamed(dir *os.File, name string, busy error) (func(), error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || int64(st.Uid) != int64(os.Getuid()) {
		_ = unix.Close(fd)
		return nil, errors.New("a lock file is not a file of this account")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, busy
		}
		return nil, err
	}
	return func() { _ = unix.Close(fd) }, nil
}

func refuseProtectedInstall(marker string) error {
	_, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}
	return errUserModeProtected
}

func (h userHost) tunnel(dir *os.File) gateTunnel {
	uid := uint32(int64(os.Getuid()) & math.MaxUint32)
	load := func() (gateRecord, recordState) {
		if refuseSharedACL(h.state.Path) != nil {
			return gateRecord{}, recordUnknown
		}
		return readUserRecord(dir, uid)
	}
	return gateTunnel{
		status: newGateStatusKeeper(func(status GateStatus) error { return writeGateStatus(dir, status) }, h.report, time.Now),
		load:   load,
		dial:   h.endpoint.dial,
		sleep:  realSuperviseClock().sleep,
		jitter: tunnelJitter,
		report: h.report,
		idle:   tunnelIdleLimit,
		now:    time.Now,
		relay:  productionGateRelay(load),

		recovery: userRecovery,
	}
}

func ServeUser(opts NodeOptions, state *NodeState) error {
	opts.watchSignals = true
	return serveUserMode(context.Background(), opts, productionUserHost(state))
}

func serveUserMode(parent context.Context, opts NodeOptions, host userHost) error {
	dir, err := host.admit()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	release, err := lockServe(dir)
	if err != nil {
		return err
	}
	defer release()
	if err := capNodeLog(host.state.Root); err != nil {
		host.report("the log could not be trimmed")
	}
	if opts.Sweep != nil {
		if err := opts.Sweep(); err != nil {
			return fmt.Errorf("stop what an earlier run left: %w", err)
		}
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	gateSide, nodeSide := net.Pipe()
	gateEnd, nodeEnd := make(chan error, 1), make(chan error, 1)
	var replaced atomic.Bool
	if host.updater != nil {
		probe := &IdleProbe{}
		opts.Idle = probe
		if updater := host.updater(probe.Quiesce); updater != nil {
			updateDone := make(chan struct{})
			defer func() {
				cancel()
				<-updateDone
			}()
			go func() {
				defer close(updateDone)
				if updater.run(ctx) {
					replaced.Store(true)
					cancel()
				}
			}()
		}
	}
	tunnel := host.tunnel(dir)
	go func() { gateEnd <- tunnel.run(ctx, gateSide) }()
	go func() { nodeEnd <- serveUserNode(ctx, opts, nodeSide) }()
	var first, second error
	select {
	case first = <-gateEnd:
		cancel()
		_ = nodeSide.Close()
		second = <-nodeEnd
	case first = <-nodeEnd:
		cancel()
		_ = gateSide.Close()
		second = <-gateEnd
	}
	if parent.Err() != nil || replaced.Load() {
		return nil
	}
	return errors.Join(ignoreCanceled(first), ignoreCanceled(second))
}

func serveUserNode(ctx context.Context, opts NodeOptions, link net.Conn) error {
	account, err := readPinFrame(link, pinCompleteWithin)
	if err != nil {
		_ = link.Close()
		return fmt.Errorf("read the paired account: %w", err)
	}
	opts.Account = account
	return opts.serve(ctx, link)
}

func ignoreCanceled(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func PairUser(server, code, name string, out func(string)) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return pairUserOn(context.Background(), productionUserHost(state), server, code, name, out, redeemUserPairing)
}

func redeemUserPairing(ctx context.Context, req pairRequest) (pairedNode, error) {
	return redeemPairingAs(ctx, req, pairHTTPSClient, pairLoopbackClient, userInstall)
}

func pairUserOn(ctx context.Context, host userHost, server, code, name string, out func(string), redeem func(context.Context, pairRequest) (pairedNode, error)) error {
	req := pairRequest{Server: server, Code: code, Name: name}
	if err := req.validate(); err != nil {
		return errors.New("the server address, the pairing code or the name is not valid")
	}
	dir, err := host.admit()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	status, phrase := redeemAndKeep(ctx, gateCredentials{dir}, req, redeem)
	switch status {
	case pairPaired:
		out(fmt.Sprintf("Paired. Confirm the computer in Settings when it shows this phrase: %s", phrase))
		out("Then run: taskto node serve")
		return nil
	case pairRefused:
		return errors.New("the server refused the code: it may be used, expired or wrong")
	case pairAlreadyPaired:
		return errors.New("this computer is already paired for this account: if it was rejected, removed or expired in Settings, run taskto node unpair, then pair again")
	case pairBusy:
		return errors.New("another pairing is in progress")
	}
	return errors.New("pairing failed: the server could not be reached or its reply was not valid")
}

func UnpairUser(state *NodeState, out func(string)) error {
	return unpairUserOn(productionUserHost(state), out)
}

func unpairUserOn(host userHost, out func(string)) error {
	dir, err := host.admit()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	release, err := lockServe(dir)
	if err != nil {
		return err
	}
	defer release()
	credentials := gateCredentials{dir}
	unlock, err := credentials.lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, name := range []string{gateCredentialName, gateStatusName} {
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	out("This computer is no longer paired. Remove it in Settings too if it is still listed, then pair again with a new code.")
	return nil
}

func LockNodeState(state *NodeState) (func(), error) {
	dir, err := state.Root.Open(".")
	if err != nil {
		return nil, err
	}
	release, err := lockServe(dir)
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	return func() {
		release()
		_ = dir.Close()
	}, nil
}

func capNodeLog(state *os.Root) error {
	logs, err := state.OpenRoot("logs")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = logs.Close() }()
	file, err := logs.OpenFile(nodeLogName, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= nodeLogLimit {
		return err
	}
	tail := make([]byte, nodeLogKeep)
	if _, err = file.ReadAt(tail, info.Size()-nodeLogKeep); err != nil {
		return err
	}
	if err = file.Truncate(0); err != nil {
		return err
	}
	_, err = file.WriteAt(tail, 0)
	return err
}
