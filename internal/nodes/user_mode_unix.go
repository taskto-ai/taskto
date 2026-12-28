//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	nodeLogName  = "node.log"
	nodeLogLimit = 1 << 20
	nodeLogKeep  = 256 << 10
)

type userHost struct {
	state      *NodeState
	marker     string
	privileges func() error
	identity   func() error
	probeAfter func(time.Duration) <-chan time.Time
	rules      *accountRules
	endpoint   tunnelEndpoint
	report     func(string)
	updater    func(quiesce func() (func(), bool)) *nodeUpdater
}

func productionUserHost(state *NodeState) userHost {
	rules := productionAccountRules(state.Path)
	return userHost{
		state:      state,
		marker:     filepath.Dir(supervisorMetadataPath),
		privileges: rules.check,
		rules:      rules,
		identity:   checkNodeIdentity,
		probeAfter: time.After,
		endpoint:   productionTunnelEndpoint(),
		report:     func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) },
		updater: func(quiesce func() (func(), bool)) *nodeUpdater {
			return productionNodeUpdater(state, func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) }, quiesce)
		},
	}
}

func (h userHost) admit() (*os.File, error) {
	if err := h.identity(); err != nil {
		return nil, err
	}
	if err := h.privileges(); err != nil {
		return nil, err
	}
	return h.openOwnState()
}

func (h userHost) admitLeaving() (*os.File, error) {
	if err := h.identity(); err != nil {
		return nil, err
	}
	if err := h.privileges(); err != nil && !errors.Is(err, errRulesUnaccepted) {
		return nil, err
	}
	return h.openOwnState()
}

func (h userHost) openOwnState() (*os.File, error) {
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

const serveProtocol = 2

func markServeProtocol(dir *os.File) error {
	fd, err := unix.Openat(int(dir.Fd()), serveLockName, unix.O_WRONLY|unix.O_TRUNC|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), serveLockName)
	defer func() { _ = file.Close() }()
	_, err = fmt.Fprintf(file, "%d\n", serveProtocol)
	return err
}

func runningServeProtocol(dir *os.File) int {
	fd, err := unix.Openat(int(dir.Fd()), serveLockName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0
	}
	file := os.NewFile(uintptr(fd), serveLockName)
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 16))
	if err != nil {
		return 0
	}
	version, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return version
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
	return serveUserProcess(context.Background(), opts, productionUserHost(state))
}

func ServeUserWithApp(opts NodeOptions, state *NodeState, app AppPipes) error {
	return serveForApp(productionUserHost(state), opts, app, func() { os.Exit(1) }, serveUserProcess)
}

func serveUserProcess(ctx context.Context, opts NodeOptions, host userHost) error {
	opts.watchSignals = true
	return serveUserMode(ctx, opts, host)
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
	if err := markServeProtocol(dir); err != nil {
		host.report("the node's version could not be written for the update command")
	}
	if err := capNodeLog(host.state.Root); err != nil {
		host.report("the log could not be trimmed")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if opts.activity == nil {
		opts.activity = &activityBoard{}
	}
	if opts.halt == nil {
		opts.halt = &workHalt{}
	}
	check := host.state.work.use(host.identity, host.report)
	if host.rules != nil {
		restricted := host.rules.restricted
		host.state.work.restricted.Store(&restricted)
		check.watch(host.rules.moved, host.privileges)
	}
	go check.keepProbing(ctx, host.privileges, host.probeAfter)
	go watchAccount(ctx, check, opts.halt.run)
	if host.updater != nil {
		probe, stopUpdater := startUpdater(ctx, cancel, host.updater)
		opts.Idle = probe
		defer stopUpdater()
	}
	return runUserMode(ctx, opts.Sweep, host.tunnel(dir), func(ctx context.Context, link net.Conn, account cliowner.Account, mark pairingMark) error {
		opts.Account, opts.pairing = account, mark
		return opts.serve(ctx, link)
	})
}

func PairUser(server, code, name string, paired func(phrase string)) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return pairUserOn(context.Background(), productionUserHost(state), server, code, name, paired, redeemUserPairing)
}

func pairUserOn(ctx context.Context, host userHost, server, code, name string, paired func(phrase string), redeem func(context.Context, pairRequest) (pairedNode, error)) error {
	req := pairRequest{Server: server, Code: code, Name: name}
	if err := req.validate(); err != nil {
		return errUserPairRequest
	}
	dir, err := host.admit()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	var mark pairingMark
	marked := func(ctx context.Context, req pairRequest) (pairedNode, error) {
		node, err := redeem(ctx, req)
		mark = pairingMarkOf(node.credential)
		return node, err
	}
	if err := pairUserStore(ctx, gateCredentials{dir}, req, paired, marked); err != nil {
		return err
	}
	host.adopt(mark)
	return nil
}

func UnpairUser(state *NodeState, out func(string)) error {
	return unpairUserOn(productionUserHost(state), out)
}

func unpairUserOn(host userHost, out func(string)) error {
	dir, err := host.admitLeaving()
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
	unlock, err := lockWithin(context.Background(), credentials, pairLockWait)
	if err != nil {
		return err
	}
	defer unlock()
	for _, name := range []string{gateCredentialName, gateStatusName} {
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	host.forgetPairedSwitches()
	host.forgetSudoRules()
	out(unpairedMessage)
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
