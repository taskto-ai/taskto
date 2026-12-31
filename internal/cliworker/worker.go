package cliworker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type Config struct {
	Layout           Layout
	Bins             map[CLI]string
	Path             string
	Overrides        map[CLI]Overrides
	Helper           string
	Isolation        *Isolation
	AdoptLegacy      bool
	OneServer        bool
	LoginState       string
	UnsafePrivileged bool
	Node             *NodeMode
	HomeSocket       string
	HomeSocketOwner  int

	precheckLocal bool

	groupExists groupChecker

	MaxTurns, MaxTurnsPerUser int
	TurnTimeout               time.Duration
	terminalIdle              time.Duration
	terminalFailure           func()
	StopGrace                 time.Duration
	Keep                      time.Duration
	AskTimeout                time.Duration
	StartTimeout              time.Duration
}

type Worker struct {
	cfg Config

	mu                   sync.Mutex
	turns                map[string]*Turn
	stoppedTurns         map[turnKey]time.Time
	born                 time.Time
	markBoot             string
	expiring             int64
	copyOps              map[int64]int
	terminals            map[string]*Terminal
	terminalSerial       int
	logins               map[loginKey]*Login
	running              int
	waiters              int
	paused               bool
	perUser              map[string]int
	unattended           map[string]int
	activeOpenCode       map[openCodeSlot]bool
	freed                chan struct{}
	named                chan struct{}
	closed               bool
	ending               bool
	revoked              bool
	wg                   sync.WaitGroup
	gates                []*gate
	helpers              map[*helperRun]struct{}
	groups               map[int]groupRec
	groupWait            time.Duration
	groupSeq             uint64
	groupCheck           atomic.Pointer[groupChecker]
	helperLaunches       atomic.Int64
	helpersBuilt         atomic.Int64
	processesStarted     atomic.Int64
	dialHookForTest      func()
	detachHookForTest    func() error
	retiredHookForTest   func(identity string)
	arrivedHookForTest   func(boot string)
	provisionHookForTest func() error
	handOffHookForTest   func()
	loginRuns            map[*Login]struct{}
	accountsMu           sync.Mutex
	volumeLock           *os.File
	bootsMu              sync.Mutex
	boots                []bootEntry
	barred               []string
	bootSeq              int64
	authorityLost        string
	installation         string
	reserved             map[string]reservation
	reservedTop          int64
	nextFree             int64
	usedHomes            map[int64]bool
	censusMu             sync.Mutex
	accounts             map[string]accountRecord
	unsyncedRecords      map[string]bool
	accountsSynced       bool
	allocateHookForTest  func() error
	adoptHookForTest     func() error
	browsers             Browsers
	node                 *nodeState
	recordSeq            atomic.Uint64
	lastLogin            time.Time

	approvals     net.Listener
	approveSocket string
	approvalsDir  string
}

var (
	ErrUnavailable = errors.New("this CLI is not installed on the worker")
	ErrTurnClash   = errors.New("a different turn has this ID")
	ErrClosed      = errors.New("the worker is shutting down")
	ErrRevoked     = errors.New("this computer was removed")
	ErrPaused      = errors.New("this computer is installing an update: try again in a minute")
	ErrHeld        = errors.New("this computer is paused: resume it in the taskto app there, or with taskto node resume, then try again")

	ErrAsksAlways = errors.New("agents on this computer always ask before they run a command or change anything, except for reading files and simple read-only commands: its account can act as root in some ways without a password, so no conversation can allow everything there. Set the conversation to ask, or run it somewhere else")

	ErrUnsafeAccount = errors.New("this computer starts nothing new: its account can act as an administrator, or that could not be checked. The taskto app there says why, or run taskto node doctor there")
)

func New(cfg Config) (*Worker, error) {
	if !supported {
		return nil, errUnsupported
	}
	if cfg.Node != nil {
		if cfg.Isolation != nil || cfg.UnsafePrivileged {
			return nil, errors.New("cliworker: a paired computer's worker runs as its own user and never privileged")
		}
		if !filepath.IsAbs(cfg.Node.StateDir) {
			return nil, errors.New("cliworker: a paired computer's state folder must be an absolute path")
		}
		cfg.Layout = Layout{Root: filepath.Join(cfg.Node.StateDir, "cli")}
		cfg.AdoptLegacy, cfg.OneServer = false, true
		cfg.MaxTurns, cfg.MaxTurnsPerUser = nodeMaxTurns, nodeMaxTurns
	}
	if cfg.Layout.Root == "" || !filepath.IsAbs(cfg.Layout.Root) {
		return nil, errors.New("cliworker: the layout's root must be an absolute path")
	}
	for cli, bin := range cfg.Bins {
		if (!cli.Valid() && cli != openCode) || !filepath.IsAbs(bin) {
			return nil, fmt.Errorf("cliworker: %s's executable must be an absolute path", cli)
		}
	}
	if cfg.Path == "" {
		cfg.Path = "/usr/local/bin:/usr/bin:/bin"
	}
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = 8
	}
	if cfg.MaxTurnsPerUser <= 0 {
		cfg.MaxTurnsPerUser = 3
	}
	if cfg.TurnTimeout <= 0 {
		cfg.TurnTimeout = DefaultTurnTimeout
	}
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = 5 * time.Second
	}
	if cfg.Keep <= 0 {
		cfg.Keep = 15 * time.Minute
	}
	if cfg.AskTimeout <= 0 {
		cfg.AskTimeout = 20 * time.Minute
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = time.Minute
	}
	cfg.AskTimeout = min(cfg.AskTimeout, replyWait-5*time.Minute)
	if cfg.Helper == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("cliworker: finding the helper: %w", err)
		}
		cfg.Helper = exe
	}
	rootMode := os.FileMode(0o700)
	if iso := cfg.Isolation; iso != nil {
		if !isolationSupported {
			return nil, errors.New("cliworker: a Unix user per taskto user needs Linux")
		}
		if os.Geteuid() != 0 {
			return nil, errors.New("cliworker: a Unix user per taskto user needs the worker to run as root")
		}
		if iso.UIDBase == 0 {
			iso.UIDBase = 100000
		}
		if err := checkUIDBase(iso.UIDBase); err != nil {
			return nil, err
		}
		if err := checkPidfds(); err != nil {
			return nil, fmt.Errorf("cliworker: %w", err)
		}
		if iso.UserFile == "" {
			iso.UserFile = "/etc/passwd"
		}
		if iso.Group == "" {
			iso.Group = "/etc/group"
		}
		rootMode = 0o711
	}
	if err := os.MkdirAll(cfg.Layout.Root, rootMode); err != nil {
		return nil, err
	}
	w := &Worker{cfg: cfg, born: time.Now(), markBoot: randomBoot(), turns: map[string]*Turn{}, logins: map[loginKey]*Login{}, perUser: map[string]int{}, accounts: map[string]accountRecord{}, freed: make(chan struct{}), named: make(chan struct{}), helpers: map[*helperRun]struct{}{}, groups: map[int]groupRec{}, groupWait: defaultGroupWait, loginRuns: map[*Login]struct{}{}}
	w.setGroupCheck(cfg.groupExists)
	if err := w.openVolume(); err != nil {
		w.closeVolume()
		return nil, err
	}
	if err := os.Chmod(cfg.Layout.Root, rootMode); err != nil {
		w.closeVolume()
		return nil, err
	}
	if err := w.sweep(); err != nil {
		w.closeVolume()
		return nil, err
	}
	if cfg.Node != nil {
		ns, err := openNodeState(*cfg.Node)
		if err != nil {
			w.closeVolume()
			return nil, err
		}
		if err := ns.loadUploads(); err != nil {
			slog.Warn("cliworker: reading the partial uploads", "err", err)
		}
		ns.startUploadSweeper(cfg.Node.UploadSweep)
		w.node = ns
	}
	if cfg.terminalFailure != nil {
		return w, nil
	}
	if err := w.listenApprovals(); err != nil {
		w.closeVolume()
		return nil, err
	}
	return w, nil
}

func (w *Worker) stateDir() string { return filepath.Join(w.cfg.Layout.Root, ".worker") }

type Browsers interface {
	StopAll(ctx context.Context, a cliowner.Account) error
	Unforget(again func(identity string) bool, before time.Time)
}

func (w *Worker) SetBrowsers(b Browsers) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.browsers = b
}

func (w *Worker) browserStopper() Browsers {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.browsers
}

func (w *Worker) bin(cli CLI) string {
	bin := w.cfg.Bins[cli]
	if bin == "" || w.cfg.Node == nil || w.cfg.Node.Trust == nil {
		return bin
	}
	return w.cfg.Node.Trust(bin)
}

func (w *Worker) heldPrograms() bool { return w.cfg.Node != nil && w.cfg.Node.Trust != nil }

func (w *Worker) Available(cli CLI) bool { return w.bin(cli) != "" }

func (w *Worker) sweep() error {
	if w.cfg.Node != nil {
		if err := w.sweepDetached(); err != nil {
			return err
		}
		if err := w.sweepProvisioning(); err != nil {
			return err
		}
		return w.sweepNodeRecords()
	}
	if iso := w.cfg.Isolation; iso != nil {
		n, err := w.killStaleUIDs()
		if n > 0 {
			slog.Warn("cliworker: stopped the CLI processes an earlier worker left running", "processes", n)
		}
		if err != nil {
			return fmt.Errorf("cliworker: stopping what an earlier worker left running: %w", err)
		}
	}
	if w.cfg.Isolation != nil && w.cfg.terminalIdle > 0 {
		deadline := time.Now().Add(uidWait)
		for {
			n, err := w.killStaleTerminalUIDs()
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
			if time.Now().After(deadline) {
				return ErrBusy
			}
			time.Sleep(time.Millisecond * 10)
		}
		names, err := entriesWithPrefix(w.cfg.Layout.Root, terminalPrefix)
		if err != nil {
			return err
		}
		for _, path := range names {
			if err := removeTree(path, true); err != nil {
				return err
			}
		}
	}
	if err := w.sweepDetached(); err != nil {
		return err
	}
	if err := w.sweepProvisioning(); err != nil {
		return err
	}
	return w.sweepPidRecords()
}

func (w *Worker) sweepProvisioning() error {
	partial, err := entriesWithPrefix(w.cfg.Layout.Root, provisionPrefix)
	if err != nil {
		return fmt.Errorf("cliworker: looking for a home an earlier worker was making: %w", err)
	}
	for _, p := range partial {
		if err := removeTree(p, w.cfg.Isolation != nil); err != nil {
			return fmt.Errorf("cliworker: removing a home an earlier worker was making: %w", err)
		}
	}
	return nil
}

func (w *Worker) sweepPidRecords() error {
	records, err := entriesWithSuffix(w.stateDir(), ".pid")
	if err != nil {
		return fmt.Errorf("cliworker: looking for the CLIs an earlier worker left running: %w", err)
	}
	for _, rec := range records {
		b, err := os.ReadFile(filepath.Clean(rec))
		if err == nil {
			pid, start, ok := parseRecord(string(b))
			if ok {
				if now, err := startTime(pid); err == nil && now == start {
					slog.Warn("cliworker: stopping a CLI left running by an earlier worker", "pgid", pid, "record", rec)
					_ = signalGroup(pid, sigKill)
				}
			}
		}
		_ = os.Remove(rec)
	}
	return nil
}

func parseRecord(s string) (pid int, start string, ok bool) {
	p, start, found := strings.Cut(strings.TrimSpace(s), " ")
	n, err := strconv.Atoi(p)
	if !found || err != nil || n <= 1 || start == "" {
		return 0, "", false
	}
	return n, start, true
}

func (w *Worker) Start(spec TurnSpec) (t *Turn, attached bool, err error) {
	if w.node != nil {
		return nil, false, ErrNotNode
	}
	if err := spec.check(); err != nil {
		return nil, false, err
	}
	return w.start(spec)
}

func (w *Worker) start(spec TurnSpec) (t *Turn, attached bool, err error) {
	return w.startWith(spec, turnOpts{})
}

var errTimePassed = badRequest{errors.New("the time to live has already passed")}

func (w *Worker) startWith(spec TurnSpec, opts turnOpts) (t *Turn, attached bool, err error) {
	bin := w.bin(spec.CLI)
	if bin == "" {
		return nil, false, ErrUnavailable
	}
	acct, err := w.resolve(spec.Account(), true)
	if err != nil {
		return nil, false, err
	}
	held := w.held()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.ending {
		return nil, false, ErrClosed
	}
	if w.revoked {
		return nil, false, ErrRevoked
	}
	if w.paused {
		return nil, false, ErrPaused
	}
	if err := w.admissible(acct, spec.CLI, spec.Slot); err != nil {
		return nil, false, err
	}
	if w.expiring != 0 && w.expiring == spec.Conversation {
		return nil, false, ErrBusy
	}
	if _, ok := w.turns[spec.ID]; !ok && w.node != nil && opts.work == nil {
		return nil, false, errNodeDir
	}
	if w.barredTurn(turnKey{acct.id, spec.ID}) {
		return nil, false, ErrStopped
	}
	if old, ok := w.turns[spec.ID]; ok {
		if old.acct.id != acct.id || old.spec.User != spec.User || old.spec.CLI != spec.CLI || old.spec.Slot != spec.Slot || old.spec.Conversation != spec.Conversation {
			return nil, false, ErrTurnClash
		}
		return old, true, nil
	}
	if held != nil {
		return nil, false, held
	}
	if w.node != nil {
		for _, other := range w.turns {
			if other.spec.Conversation == spec.Conversation && (!other.Over() || w.groupHeld(other)) {
				return nil, false, ErrTurnClash
			}
		}
	}
	if !opts.deadline.IsZero() && !opts.deadline.After(time.Now()) {
		return nil, false, errTimePassed
	}
	var release func()
	if opts.tools != nil {
		tools, rel, err := opts.tools()
		if err != nil {
			return nil, false, err
		}
		spec.Tools, release = &tools, rel
	}
	if opts.bind != nil {
		if err := opts.bind(); err != nil {
			if release != nil {
				release()
			}
			return nil, false, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !opts.deadline.IsZero() {
		ctx, cancel = context.WithDeadline(context.Background(), opts.deadline)
	}
	t = &Turn{toolsRelease: release, spec: spec, acct: acct, cancel: cancel, changed: make(chan struct{}), ended: make(chan struct{}), told: make(chan struct{}), work: opts.work, dir: opts.dir, fallback: opts.fallback, ttl: opts.ttl, timed: !opts.deadline.IsZero(), began: time.Now(), asks: w.cfg.askBudget(spec)}
	if opts.notice != "" {
		t.push(Event{Type: EventNotice, Text: opts.notice})
	}
	context.AfterFunc(ctx, t.revokeTools)
	w.turns[spec.ID] = t
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		release := w.holdAwake()
		w.run(ctx, t, bin)
		release()
		w.forgetAfterKeep(spec.ID, t)
	}()
	return t, false, nil
}

func (w *Worker) Turn(id string) (*Turn, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t, ok := w.turns[id]
	return t, ok
}

func (w *Worker) TurnOf(a cliowner.Account, id string) (*Turn, bool) {
	if w.retired(a.Identity) {
		return nil, false
	}
	t, ok := w.Turn(id)
	if !ok || t.acct.id != a.Identity || t.spec.User != a.User {
		return nil, false
	}
	return t, true
}

func (w *Worker) Stop(id string) {
	if t, ok := w.Turn(id); ok {
		t.stop()
	}
}

func (w *Worker) StopTurnOf(a cliowner.Account, id string) {
	if t, ok := w.TurnOf(a, id); ok {
		t.stop()
	}
}

func (w *Worker) Close() {
	w.mu.Lock()
	w.closed = true
	if w.node != nil && w.node.stopFiles != nil {
		w.node.stopFiles()
	}
	stopUploads := func() {}
	if w.node != nil && w.node.stopUploads != nil {
		stopUploads = w.node.stopUploads
	}
	for _, term := range w.terminals {
		term.cancel()
	}
	turns := make([]*Turn, 0, len(w.turns))
	for _, t := range w.turns {
		turns = append(turns, t)
	}
	for _, l := range w.logins {
		l.cancel()
	}
	w.mu.Unlock()
	stopUploads()
	for _, t := range turns {
		t.stop()
	}
	w.closeApprovals()
	w.wg.Wait()
	w.closeVolume()
}

func (w *Worker) closeVolume() {
	if w.volumeLock != nil {
		_ = w.volumeLock.Close()
		w.volumeLock = nil
	}
}

type openCodeSlot struct {
	owner string
	slot  Slot
}

func (w *Worker) acquire(ctx context.Context, t *Turn) error {
	waiting := false
	key := openCodeSlot{t.acct.id, t.spec.Slot}
	for {
		w.mu.Lock()
		if err := ctx.Err(); err != nil {
			if waiting {
				w.waiters--
			}
			w.mu.Unlock()
			return err
		}
		openCodeTurn := t.spec.CLI == openCode
		if w.hasSlot(t) &&
			(!openCodeTurn || !w.activeOpenCode[key]) {
			w.running++
			if waiting {
				w.waiters--
			}
			w.perUser[t.acct.id]++
			w.countUnattended(t, 1)
			if openCodeTurn {
				if w.activeOpenCode == nil {
					w.activeOpenCode = make(map[openCodeSlot]bool)
				}
				w.activeOpenCode[key] = true
			}
			w.mu.Unlock()
			return nil
		}
		freed := w.freed
		first := !waiting
		if first {
			w.waiters++
			waiting = true
		}
		w.mu.Unlock()
		if first {
			t.emit(Event{Type: EventNotice, Text: "waiting for another turn to finish"})
		}
		select {
		case <-freed:
		case <-ctx.Done():
			w.mu.Lock()
			w.waiters--
			w.mu.Unlock()
			return ctx.Err()
		}
	}
}

type Occupancy struct {
	Running       int `json:"running"`
	Waiting       int `json:"waiting"`
	MaxTurns      int `json:"max_turns"`
	MaxPerUser    int `json:"max_per_user"`
	BusiestPerson int `json:"busiest_person"`
}

func (w *Worker) Occupancy() Occupancy {
	w.mu.Lock()
	defer w.mu.Unlock()
	busiest := 0
	for _, n := range w.perUser {
		busiest = max(busiest, n)
	}
	return Occupancy{Running: w.running, Waiting: w.waiters, MaxTurns: w.cfg.MaxTurns, MaxPerUser: w.cfg.MaxTurnsPerUser, BusiestPerson: busiest}
}

func (w *Worker) release(t *Turn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := t.acct.id
	if t.spec.CLI == openCode {
		delete(w.activeOpenCode, openCodeSlot{id, t.spec.Slot})
	}
	w.running--
	w.countUnattended(t, -1)
	if w.perUser[id]--; w.perUser[id] <= 0 {
		delete(w.perUser, id)
	}
	close(w.freed)
	w.freed = make(chan struct{})
}

func (w *Worker) sessionNamed() {
	w.mu.Lock()
	defer w.mu.Unlock()
	close(w.named)
	w.named = make(chan struct{})
}

func (w *Worker) run(ctx context.Context, t *Turn, bin string) {
	defer t.closeWork()
	if err := w.acquire(ctx, t); err != nil {
		if t.timed && errors.Is(err, context.DeadlineExceeded) {
			t.finish(Event{Type: EventDone, Status: StatusFailed, Text: fmt.Sprintf("the turn ran out of its %s before it started", t.ttl)})
			return
		}
		t.finish(Event{Type: EventDone, Status: StatusStopped, Text: "stopped before it started"})
		return
	}
	defer w.release(t)
	if w.node != nil && w.node.refuse.AccountUnsafe() {
		t.finish(Event{Type: EventDone, Status: StatusFailed, Text: ErrUnsafeAccount.Error()})
		return
	}
	if w.node != nil && w.node.run != nil {
		t.finish(w.node.run(ctx, t, bin))
		return
	}
	spec := t.spec
	done, missing := w.runCLI(ctx, t, bin, spec)
	if missing && ctx.Err() == nil && t.mayRetry(spec.CLI) && (w.node == nil || !w.groupHeld(t)) {
		t.emit(Event{Type: EventNotice, Text: "the CLI's session for this conversation was gone: starting a new one"})
		spec.Resume, spec.Session = false, ""
		if spec.CLI != Codex {
			spec.Session = t.freshSession()
		}
		if spec.FreshPrompt != "" {
			spec.Prompt = spec.FreshPrompt
		}
		done, _ = w.runCLI(ctx, t, bin, spec)
	}
	if t.work != nil {
		done.Text = cut(done.Text, maxEventText)
	}
	t.finish(done)
}

func (w *Worker) runCLI(ctx context.Context, t *Turn, bin string, spec TurnSpec) (Event, bool) {
	failed := func(format string, args ...any) (Event, bool) {
		msg := fmt.Sprintf(format, args...)
		slog.Error("cliworker: a turn could not start", "turn", spec.ID, "cli", spec.CLI, "err", msg)
		if t.work != nil {
			return Event{Type: EventDone, Status: StatusFailed, Text: "the CLI could not start"}, false
		}
		return Event{Type: EventDone, Status: StatusFailed, Text: "the CLI could not start: " + msg}, false
	}
	if !turnIDPattern.MatchString(spec.ID) {
		return failed("invalid turn ID")
	}
	var rolloutStart int64
	if spec.CLI == Codex && spec.Resume {
		rolloutStart = w.rolloutSize(ctx, t.acct, spec.Slot, spec.Session)
	}
	c := turnCommand(spec)
	var agy *AntigravityTurn
	if spec.CLI == Antigravity {
		turn, refusal, ok := w.planAntigravity(ctx, t, bin, spec)
		if !ok {
			return refusal, false
		}
		agy, c = &turn, command{args: turn.Args}
	}
	req := helperRequest{
		Op: "exec", CLI: spec.CLI, Slot: spec.Slot, Proxy: spec.Proxy, Tools: spec.Tools, Bin: bin, Args: c.args, Conversation: spec.Conversation, PromptFile: c.promptFile, Permissions: spec.Permissions, KeepToolsURL: spec.KeepToolsURL, Apart: spec.NoFiles,
	}
	if t.work != nil {
		req.Conversation, req.HeldDir = 0, true
	}
	record := w.nodeRecord("turn", spec.ID)
	req.Record = record
	cmd, header, err := w.helperCommand(t.acct, req)
	if err != nil {
		return failed("%v", err)
	}
	if t.work != nil {
		cmd.ExtraFiles = []*os.File{t.work}
	}
	var stdin io.WriteCloser
	if spec.CLI == openCode {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return failed("%v", err)
		}
		defer stdin.Close()
	} else if agy != nil {
		cmd.Stdin = io.MultiReader(bytes.NewReader(header), bytes.NewReader(agy.Stdin))
	} else {
		cmd.Stdin = io.MultiReader(bytes.NewReader(header), strings.NewReader(spec.Prompt))
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return failed("%v", err)
	}
	stderr := &tailBuffer{max: 4 << 10}
	cmd.Stderr = stderr
	if err := w.launchTurn(ctx, t, spec.Session, cmd); err != nil {
		switch {
		case errors.Is(err, ErrRevoked), errors.Is(err, ErrStopped):
			return Event{Type: EventDone, Status: StatusStopped, Text: "stopped before it started"}, false
		case errors.Is(err, errUnconfirmed):
			return Event{Type: EventDone, Status: StatusStopped, Text: errUnconfirmed.Error()}, false
		}
		return failed("%v", err)
	}
	pgid := cmd.Process.Pid
	t.setGroup(pgid)
	defer w.trackGroup(pgid, t.acct.id, spec.CLI, spec.Slot)()
	if record == "" {
		record = filepath.Join(w.stateDir(), spec.ID+".pid")
		if start, err := startTime(pgid); err == nil {
			if err := os.WriteFile(record, []byte(strconv.Itoa(pgid)+" "+start+"\n"), 0o600); err != nil {
				slog.Warn("cliworker: recording a turn's process group", "turn", spec.ID, "err", err)
			}
		}
		defer os.Remove(record)
	} else {
		defer w.dropRecord(t, record, pgid)
	}

	exchangeCtx, cancelExchange := context.WithCancel(ctx)
	defer cancelExchange()
	var stopped stopReason
	stopCh := make(chan stopReason, 1)
	exited := make(chan struct{})
	stopperDone := make(chan struct{})
	began, waitedBefore := time.Now(), t.waitedFor()
	go func() {
		defer close(stopperDone)
		timeout := time.NewTimer(w.cfg.TurnTimeout)
		defer timeout.Stop()
		if t.timed {
			timeout.Stop()
		}
		var why stopReason
		for why == 0 {
			select {
			case <-exited:
				return
			case <-ctx.Done():
				why = stopByUser
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					why = stopByTimeout
				}
			case <-timeout.C:
				if left := w.cfg.TurnTimeout - time.Since(began) + t.waitedFor() - waitedBefore; left > 0 {
					timeout.Reset(left)
					continue
				}
				why = stopByTimeout
			case why = <-stopCh:
			}
		}
		select {
		case <-exited:
			return
		default:
		}
		stopped = why
		t.markStopping()
		cancelExchange()
		_ = signalGroup(pgid, sigTerm)
		grace := time.NewTimer(w.cfg.StopGrace)
		defer grace.Stop()
		select {
		case <-exited:
		case <-grace.C:
			_ = signalGroup(pgid, sigKill)
		}
	}()

	var session string
	sink := func(e Event) {
		if e.Type == EventSession {
			if session == "" {
				session = e.Session
			}
			t.addSession(e.Session)
			t.markReported()
			w.sessionNamed()
		}
		t.emit(e)
	}
	p := newParser(spec.CLI, sink)
	var agyOut bytes.Buffer
	var acpDone Event
	var bypassed atomic.Bool
	linesDone := make(chan struct{})
	go func() {
		defer close(linesDone)
		if agy != nil {
			collectAntigravity(stdout, &agyOut)
			return
		}
		if stdin != nil {
			acpDone = w.exchangeOpenCode(exchangeCtx, t, spec, stdout, stdin, header, p.emit, func() {
				bypassed.Store(true)
				t.revoke()
				cancelExchange()
				_ = signalGroup(pgid, sigKill)
			})
			_ = stdin.Close()
			if acpDone.Status == StatusFailed || acpDone.Status == StatusLoginRequired {
				stopCh <- stopProtocol
			}
			return
		}
		readLines(stdout, func(line []byte) {
			wasLogin := p.login
			p.line(line)
			if p.login && !wasLogin {
				select {
				case stopCh <- stopLogin:
				default:
				}
			}
		})
	}()
	unreaped := waitLeader(pgid)
	if unreaped {
		close(exited)
		cancelExchange()
		<-stopperDone
		_ = signalGroup(pgid, sigKill)
		select {
		case <-linesDone:
		case <-time.After(5 * time.Second):
			_ = stdout.Close()
			<-linesDone
		}
	} else {
		<-linesDone
	}
	waitErr := cmd.Wait()
	if !unreaped {
		close(exited)
		<-stopperDone
		_ = signalGroup(pgid, sigKill)
	}

	if stdin != nil {
		acpDone.Exit = exitCode(waitErr)
		switch {
		case bypassed.Load():
			acpDone.Status, acpDone.Text = StatusFailed, openCodeStoppedText
		case stopped == stopByTimeout:
			acpDone.Status, acpDone.Text = StatusFailed, fmt.Sprintf("the CLI ran longer than %s and was stopped", w.cfg.TurnTimeout)
		case stopped == stopByUser || ctx.Err() != nil:
			acpDone.Status, acpDone.Text = StatusStopped, "stopped"
		case acpDone.Status == StatusOK && waitErr != nil:
			acpDone.Status, acpDone.Text = StatusFailed, "OpenCode exited unsuccessfully"
		}
		return acpDone, false
	}
	if agy != nil {
		return w.antigravityDone(ctx, *agy, spec, agyOut.Bytes(), exitCode(waitErr), stderr.String(), stopped, sink), false
	}
	if spec.CLI == Codex {
		thread := session
		if thread == "" {
			thread = spec.Session
		}
		if spec.Resume && thread != spec.Session {
			rolloutStart = -1
		}
		if limits := w.codexLimits(t.acct, spec.Slot, thread, rolloutStart); len(limits) > 0 {
			t.emit(Event{Type: EventUsage, Limits: limits})
		}
		if p.counted {
			if last := w.codexLastCall(t.acct, spec.Slot, thread); last != nil {
				t.emit(Event{Type: EventUsage, Last: last})
			}
		}
	}

	if exitPauseForTest != nil {
		exitPauseForTest()
	}
	why := stopped
	if why == stopNone && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		why = stopByTimeout
	}
	shown := t.publicStderr(stderr.String())
	code := exitCode(waitErr)
	done := Event{Type: EventDone, Exit: code}
	completed := code != nil && *code == 0 && p.failed == "" && (p.result || (spec.CLI == Codex && p.answer != "")) && (t.work == nil || why == stopNone)
	switch {
	case p.login || why == stopLogin:
		done.Status, done.Text = StatusLoginRequired, spec.CLI.Name()+" needs you to sign in again"
	case completed:
		done.Status, done.Text = StatusOK, p.answer
	case why == stopByUser:
		done.Status, done.Text = StatusStopped, "stopped"
	case why == stopByTimeout:
		done.Status, done.Text = StatusFailed, fmt.Sprintf("the CLI ran longer than %s and was stopped", t.limit(w.cfg.TurnTimeout))
	case p.failed != "" && (code == nil || *code != 0) && authFailure.MatchString(shown):
		done.Status, done.Text = StatusLoginRequired, spec.CLI.Name()+" needs you to sign in again"
		t.emit(Event{Type: EventLoginRequired, Text: cut(shown, maxToolText)})
	case p.failed != "":
		done.Status, done.Text = StatusFailed, cut(p.failed, maxEventText)
	case code == nil || *code != 0:
		done.Status, done.Text = StatusFailed, failureText(spec.CLI, code, shown)
		if authFailure.MatchString(shown) {
			done.Status, done.Text = StatusLoginRequired, spec.CLI.Name()+" needs you to sign in again"
			t.emit(Event{Type: EventLoginRequired, Text: cut(shown, maxToolText)})
		}
	case spec.CLI != Codex && !p.result:
		done.Status, done.Text = StatusFailed, "the CLI ended without a result"
	default:
		done.Status, done.Text = StatusOK, p.answer
	}
	missing := spec.Resume && done.Status == StatusFailed && !p.activity &&
		(sessionMissing[spec.CLI].MatchString(p.failed) || sessionMissing[spec.CLI].MatchString(stderr.String()))
	return done, missing
}

var sessionMissing = map[CLI]*regexp.Regexp{
	Claude: regexp.MustCompile(`No conversation found with session ID: \S+`),
	Codex:  regexp.MustCompile(`no rollout found for thread id \S+`),
	Grok:   regexp.MustCompile(`(?i)session \S+ (not found|does not exist)`),
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

type stopReason int

const (
	stopNone stopReason = iota
	stopByUser
	stopByTimeout
	stopLogin
	stopProtocol
)

func exitCode(err error) *int {
	var ee *exec.ExitError
	switch {
	case err == nil:
		c := 0
		return &c
	case errors.As(err, &ee) && ee.ExitCode() >= 0:
		c := ee.ExitCode()
		return &c
	}
	return nil
}

func (t *Turn) publicStderr(s string) string {
	if t.work != nil && strings.Contains(s, "cli-helper:") {
		return ""
	}
	return s
}

func failureText(cli CLI, code *int, stderr string) string {
	msg := cli.Name() + " failed"
	if code != nil {
		msg += " (exit " + strconv.Itoa(*code) + ")"
	} else {
		msg += " (stopped by a signal)"
	}
	if s := strings.TrimSpace(stderr); s != "" {
		msg += ": " + cut(s, maxToolText)
	}
	return msg
}

func readLines(r io.Reader, fn func([]byte)) {
	br := bufio.NewReaderSize(r, 64<<10)
	var long []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 || isPrefix {
			long = append(long, chunk...)
			if len(long) > 16<<20 {
				long = long[:0]
				for isPrefix && err == nil {
					_, isPrefix, err = br.ReadLine()
				}
				continue
			}
		}
		if !isPrefix && len(long) > 0 {
			fn(long)
			long = long[:0]
		}
		if err != nil {
			return
		}
	}
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
