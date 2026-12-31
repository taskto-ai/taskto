package cliworker

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

var SignInURLForTest = signInURL

var ReadOnlyForTest = readOnly

var RunApproveForTest = runApprove

func (w *Worker) LayoutForTest() Layout { return w.cfg.Layout }

func (w *Worker) AllowLocalPrecheckForTest() { w.cfg.precheckLocal = true }

var ApprovalSocketForTest = approvalSocket

func LogRouteForTest(r io.Reader, user int64) { logRoute(io.NopCloser(r), user) }

func ToolsReadOnlyForTest(t *Tools, cli CLI, tool string, input []byte) bool {
	return t.readOnly(cli, tool, input)
}

func (w *Worker) HelperLaunchesForTest() int64 { return w.helperLaunches.Load() }

func (w *Worker) TrackGroupForTest(pgid int, user int64, cli CLI, slot Slot) {
	w.trackGroup(pgid, IdentityForTest(user), cli, slot)
}

func (w *Worker) DropStaleGroupForTest(pgid int, seq uint64) bool {
	w.dropGroups([]groupSeen{{pgid, seq}})
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.groups[pgid]
	return ok
}

func (w *Worker) GroupSeqForTest(pgid int) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.groups[pgid].seq
}

func (w *Worker) SetGroupWaitForTest(d time.Duration) { w.groupWait = d }

const TestBoot = "00000000000000000000000000000b00"

const TestInstallation = "00000000000000000000000000000c00"

func IdentityForTest(user int64) string { return fmt.Sprintf("%032x", user) }

func AccountForTest(user int64) cliowner.Account {
	return cliowner.Account{User: user, Identity: IdentityForTest(user), Boot: TestBoot, Installation: TestInstallation}
}

func (w *Worker) HomeForTest(a cliowner.Account) int64 {
	if r, ok, err := w.find(a.Identity); err == nil && ok {
		return r.Home
	}
	acct, err := w.resolve(a, true)
	if err != nil {
		panic(err)
	}
	return acct.home
}

func (w *Worker) AccountFileForTest(identity string) string { return w.accountFile(identity) }

func (w *Worker) CounterFileForTest() string { return w.counterFile() }

func (w *Worker) SetAllocateHookForTest(f func() error) { w.allocateHookForTest = f }

const FirstHomeForTest = firstHome

func (l Layout) LegacyDirForTest(user int64) string { return l.legacy(user) }

func (w *Worker) GroupsForTest() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.groups)
}

const MaxUIDForTest = maxUID

func (w *Worker) SetDialHookForTest(f func()) { w.dialHookForTest = f }

func (w *Worker) HelpersBuiltForTest() int64 { return w.helpersBuilt.Load() }

func (w *Worker) GatedForTest(user int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.gated(IdentityForTest(user), "", "")
}

func (w *Worker) SetAdoptHookForTest(f func() error) { w.adoptHookForTest = f }

func (c *Remote) TurnForTest(spec TurnSpec) *RemoteTurn { return &RemoteTurn{c: c, spec: spec} }

func (w *Worker) SetHandOffHookForTest(f func()) { w.handOffHookForTest = f }

func (w *Worker) CrashForTest() { w.closeVolume() }

func (w *Worker) RetireOnlyForTest(identity string) error { return w.retire(identity, 0) }

const MaxHomeForTest = maxHome

func (w *Worker) SetProvisionHookForTest(f func() error) { w.provisionHookForTest = f }

func (w *Worker) HoldCensusForTest() (release func()) {
	w.censusMu.Lock()
	return w.censusMu.Unlock
}

func (w *Worker) ReservedForTest(boot string) (int64, bool) {
	w.bootsMu.Lock()
	defer w.bootsMu.Unlock()
	r, ok := w.reserved[boot]
	return r.seq, ok
}

func (w *Worker) LatestBootForTest() string { return w.latestBoot() }

func (w *Worker) SetArrivedHookForTest(f func(boot string)) { w.arrivedHookForTest = f }

func (w *Worker) SetRetiredHookForTest(f func(identity string)) { w.retiredHookForTest = f }

func (w *Worker) SetDetachHookForTest(f func() error) { w.detachHookForTest = f }

func (w *Worker) NodeHomeForTest(user int64) int64 {
	acct, err := w.resolve(cliowner.Account{User: user, Identity: IdentityForTest(user)}, true)
	if err != nil {
		panic(err)
	}
	return acct.home
}

func SetNodeStopWaitForTest(d time.Duration) func() {
	old := nodeStopWait
	nodeStopWait = d
	return func() { nodeStopWait = old }
}

func SetGroupLiveForTest(f func(int) bool) func() {
	old := groupLiveNow
	groupLiveNow = f
	return func() { groupLiveNow = old }
}

func (t *Turn) GroupForTest() int { return t.group() }

func (w *Worker) StoppingForTest(id string) bool {
	t, ok := w.Turn(id)
	return ok && t.isStopping()
}

func (t *Turn) WorkClosedForTest() bool {
	if t.work == nil {
		return false
	}
	_, err := t.work.Stat()
	return err != nil
}

func SetFaultForTest(f func(op, path string) error) func() {
	faultForTest = f
	return func() { faultForTest = nil }
}

func (w *Worker) StartNodeAtForTest(ctx context.Context, arrived time.Time, spec NodeTurnSpec) (bool, error) {
	return w.startNodeAt(ctx, arrived, spec)
}

func SetExitPauseForTest(f func()) func() {
	exitPauseForTest = f
	return func() { exitPauseForTest = nil }
}

func SetRecordWaitForTest(d time.Duration) func() {
	old := recordWait
	recordWait = d
	return func() { recordWait = old }
}

func (w *Worker) SetGroupExistsForTest(f func(int) bool) func() {
	old := w.setGroupCheck(f)
	return func() { w.setGroupCheck(old) }
}

func (w *Worker) StateDirForTest() string { return w.stateDir() }

func SetStartPauseForTest(f func()) func() {
	startPauseForTest = f
	return func() { startPauseForTest = nil }
}

func ReadOnlyResolvedForTest(tool string, input []byte, dir string) bool {
	return readOnlyIn(tool, input, reach{root: dir, base: dir, resolve: true})
}

var TasktoCallForTest = tasktoCall

func SetNodePollWaitForTest(d time.Duration) func() {
	old := nodePollWait
	nodePollWait = d
	return func() { nodePollWait = old }
}

func (w *Worker) InstallationForTest() string {
	w.bootsMu.Lock()
	defer w.bootsMu.Unlock()
	return w.installation
}

func (l *Login) HoldCodeWriteForTest() func() {
	l.wmu.Lock()
	return l.wmu.Unlock
}

func (l *Login) AttemptForTest() int64 { return l.attempt() }

func SetLoginClockForTest(f func() time.Time) func() {
	old := loginClock
	loginClock = f
	return func() { loginClock = old }
}

type blockedInput struct {
	real    io.WriteCloser
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockedInput) Write(p []byte) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return len(p), nil
}

func (b *blockedInput) Close() error { return b.real.Close() }

func (l *Login) BlockInputForTest() (entered <-chan struct{}, release func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := &blockedInput{real: l.stdin, entered: make(chan struct{}), release: make(chan struct{})}
	l.stdin = b
	var once sync.Once
	return b.entered, func() { once.Do(func() { close(b.release) }) }
}

type brokenInput struct{ real io.WriteCloser }

func (b *brokenInput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func (b *brokenInput) Close() error { return b.real.Close() }

func (l *Login) BreakInputForTest() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stdin = &brokenInput{real: l.stdin}
}

func SetLaunchPauseForTest(f func()) func() {
	launchPauseForTest = f
	return func() { launchPauseForTest = nil }
}

func (w *Worker) ProcessesStartedForTest() int64 { return w.processesStarted.Load() }

func (w *Worker) RevokedForTest() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.revoked
}

func SetLoginTimeoutForTest(d time.Duration) func() {
	old := loginTimeout
	loginTimeout = d
	return func() { loginTimeout = old }
}

func (w *Worker) AskForTest(t *Turn, tool, input string) (bool, string) { return w.ask(t, tool, input) }

func (w *Worker) UnattendedForTest() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, v := range w.unattended {
		n += v
	}
	return n
}
