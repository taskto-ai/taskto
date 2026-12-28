package nodes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

type NodeState struct {
	Path  string
	root  string
	owner *windows.SID
	work  workGuard
}

func (s *NodeState) Close() error { return nil }

func (s *NodeState) policy() winsec.Private { return winsec.Private{Owner: s.owner} }

func (s *NodeState) store() *windowsGate {
	return &windowsGate{dir: s.Path, policy: s.policy()}
}

func OpenNodeState() (*NodeState, error) {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return nil, err
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return nil, err
	}
	return openNodeStateAt(root, owner)
}

func openNodeStateAt(root string, owner *windows.SID) (*NodeState, error) {
	if err := winsec.CheckOwnedDir(root, owner); err != nil {
		return nil, err
	}
	policy := winsec.Private{Owner: owner}
	dir := root
	for _, part := range []string{"taskto", "node"} {
		dir = filepath.Join(dir, part)
		if err := policy.EnsureDir(dir); err != nil {
			return nil, err
		}
	}
	return &NodeState{Path: dir, root: root, owner: owner}, nil
}

type userHost struct {
	state      *NodeState
	privileges func() error
	protected  func() error
	endpoint   tunnelEndpoint
	report     func(string)
	updater    func(quiesce func() (func(), bool)) *nodeUpdater
}

func productionUserHost(state *NodeState) userHost {
	report := func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node: %s\n", message) }
	return userHost{
		state:      state,
		privileges: func() error { return privcheck.CheckNode(windows.GetCurrentProcessToken()) },
		protected:  refuseProtectedInstall,
		endpoint:   productionTunnelEndpoint(),
		report:     report,
		updater:    func(quiesce func() (func(), bool)) *nodeUpdater { return productionNodeUpdater(state, report, quiesce) },
	}
}

func refuseProtectedInstall() error {
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return err
	}
	return refuseProtectedAt(filepath.Join(data, "taskto"))
}

func refuseProtectedAt(parent string) error {
	for _, name := range []string{"node", "node-gate"} {
		_, err := os.Lstat(filepath.Join(parent, name))
		if err == nil {
			return errUserModeProtected
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (h userHost) refuse() error {
	if err := h.privileges(); err != nil {
		return err
	}
	return h.protected()
}

func (h userHost) admit() (*windowsGate, error) {
	if err := h.refuse(); err != nil {
		return nil, err
	}
	return h.checkedStore()
}

func (h userHost) checkedStore() (*windowsGate, error) {
	if err := h.state.policy().CheckDir(h.state.Path); err != nil {
		return nil, err
	}
	return h.state.store(), nil
}

func (h userHost) lockServe() (func(), error) {
	f, err := h.state.policy().Lock(h.state.Path, serveLockName)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errServeRunning
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func (h userHost) tunnel(store *windowsGate) gateTunnel {
	return gateTunnel{
		status: newGateStatusKeeper(store.writeStatus, h.report, time.Now),
		load:   store.load,
		dial:   h.endpoint.dial,
		sleep: func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		},
		jitter: tunnelJitter,
		report: h.report,
		idle:   tunnelIdleLimit,
		now:    time.Now,
		relay:  productionGateRelay(store.load),

		recovery: userRecovery,
	}
}

func ServeUser(opts NodeOptions, state *NodeState) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, end := watchKeeperParent(ctx, os.Getenv)
	defer end()
	return serveUserMode(ctx, opts, productionUserHost(state))
}

func ServeUserWithApp(opts NodeOptions, state *NodeState, app AppPipes) error {
	return serveForApp(productionUserHost(state), opts, app, func() { os.Exit(1) }, serveUserMode)
}

type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }

func (e *PermanentError) Unwrap() error { return e.Err }

func serveUserMode(parent context.Context, opts NodeOptions, host userHost) error {
	if err := host.refuse(); err != nil {
		return &PermanentError{Err: err}
	}
	release, err := host.lockServe()
	if err != nil {
		return err
	}
	defer release()
	store, err := host.checkedStore()
	if err != nil {
		return &PermanentError{Err: err}
	}
	opts.allowed = host.privileges
	host.state.work.use(host.privileges, host.report)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if host.updater != nil {
		probe, stopUpdater := startUpdater(ctx, cancel, host.updater)
		opts.Idle = probe
		defer stopUpdater()
	}
	return runUserMode(ctx, opts.Sweep, host.tunnel(store), opts.serve)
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
	store, err := host.admit()
	if err != nil {
		return err
	}
	var mark pairingMark
	marked := func(ctx context.Context, req pairRequest) (pairedNode, error) {
		node, err := redeem(ctx, req)
		mark = pairingMarkOf(node.credential)
		return node, err
	}
	if err := pairUserStore(ctx, store, req, paired, marked); err != nil {
		return err
	}
	host.adopt(mark)
	return nil
}

func UnpairUser(state *NodeState, out func(string)) error {
	return unpairUserOn(productionUserHost(state), out)
}

func unpairUserOn(host userHost, out func(string)) error {
	if err := host.refuse(); err != nil {
		return err
	}
	release, err := host.lockServe()
	if err != nil {
		return err
	}
	defer release()
	store, err := host.checkedStore()
	if err != nil {
		return err
	}
	unlock, err := store.lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, name := range []string{"credential", "status.json"} {
		if err := store.policy.Remove(store.dir, name); err != nil {
			return err
		}
	}
	host.forgetPairedSwitches()
	out(unpairedMessage)
	return nil
}

func memberOfAdministrators(token windows.Token) bool {
	groups, err := token.GetTokenGroups()
	if err != nil {
		return false
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return true
		}
	}
	return false
}

func UserModeInstalled() (bool, error) {
	if _, err := productionRunEntry().get(); err == nil {
		return true, nil
	} else if !errors.Is(err, registry.ErrNotExist) {
		return false, err
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return false, err
	}
	return userModeStateAt(root)
}

func userModeStateAt(localAppData string) (bool, error) {
	_, err := os.Lstat(filepath.Join(localAppData, "taskto", "node", windowsCredentialName))
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return false, nil
}
