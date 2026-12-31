package browser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

type Host interface {
	Bin(prog Program) string
	Start(a cliowner.Account, spec ProcSpec, extra []*os.File) (*exec.Cmd, error)
	DialVNC(ctx context.Context, a cliowner.Account) (io.ReadWriteCloser, error)
	Clean(a cliowner.Account) error
	Purge(a cliowner.Account) error
}

type desktopHost interface {
	Host
	CanShow() bool
	DownloadDir(kind Kind) (string, error)
	Stopped(kind Kind, pgid int)
	LeaderGone(kind Kind, pgid int)
}

type Config struct {
	Host                    Host
	Idle                    time.Duration
	PersonalIdle            time.Duration
	Now                     func() time.Time
	Max                     int
	NoSandbox               bool
	StartTimeout, StopGrace time.Duration
	Tick                    time.Duration
	Allow                   func(a cliowner.Account) error
	Fence                   func(ctx context.Context, a cliowner.Account, do func() error) error
	Filter                  *FilterConfig
}

func (m *Manager) allowed(a cliowner.Account) error {
	if m.cfg.Allow == nil {
		return nil
	}
	return m.cfg.Allow(a)
}

type managedDesktop struct {
	available func(Kind) bool
	open      func(context.Context, cliowner.Account, Kind) (*cdp, io.Closer, error)
}

type Manager struct {
	own atomic.Pointer[Own]

	managed *managedDesktop
	cfg     Config
	desk    desktopHost

	mu        sync.Mutex
	sessions  map[key]*session
	stopping  map[key][]*session
	forgotten map[string]time.Time
	closed    bool
	stopTick  chan struct{}
	wg        sync.WaitGroup
}

type key struct {
	id   string
	kind Kind
}

type session struct {
	key      key
	acct     cliowner.Account
	ready    chan struct{}
	err      error
	inst     *instance
	browser  io.Closer
	procs    []*exec.Cmd
	waits    []chan struct{}
	chromium *exec.Cmd
	route    *routeWant
	closers  []io.Closer
	cancel   context.CancelFunc
	leader   <-chan struct{}

	superseded bool
	lastUse    time.Time
	live       int
	conns      map[*liveConn]struct{}
	ending     bool
	ended      chan struct{}
	gone       chan struct{}
}

func NewManager(cfg Config) *Manager {
	return newManager(cfg, nil)
}

func newManager(cfg Config, managed *managedDesktop) *Manager {
	if cfg.Idle <= 0 {
		cfg.Idle = 5 * time.Minute
	}
	if cfg.Max <= 0 {
		cfg.Max = 4
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = 30 * time.Second
	}
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = 5 * time.Second
	}
	if cfg.Tick <= 0 {
		cfg.Tick = 15 * time.Second
	}
	desk, _ := cfg.Host.(desktopHost)
	if (desk != nil || managed != nil) && cfg.PersonalIdle <= 0 {
		cfg.PersonalIdle = DesktopPersonalIdle
	}
	m := &Manager{managed: managed, cfg: cfg, desk: desk, sessions: map[key]*session{}, stopping: map[key][]*session{}, forgotten: map[string]time.Time{}, stopTick: make(chan struct{})}
	m.wg.Add(1)
	go m.idleLoop()
	return m
}

func (m *Manager) now() time.Time {
	if m.cfg.Now != nil {
		return m.cfg.Now()
	}
	return time.Now()
}

func (m *Manager) idleFor(kind Kind) time.Duration {
	if kind == Personal && m.cfg.PersonalIdle > 0 {
		return m.cfg.PersonalIdle
	}
	return m.cfg.Idle
}

func (m *Manager) Available(kind Kind) bool {
	if m.managed != nil {
		return m.managed.available(kind)
	}
	h := m.cfg.Host
	if h == nil || h.Bin(Chromium) == "" {
		return false
	}
	if m.desk != nil {
		return kind == Testing || m.desk.CanShow()
	}
	return kind == Testing || (h.Bin(Xvfb) != "" && h.Bin(X11vnc) != "")
}

type State struct {
	Available bool       `json:"available"`
	Running   bool       `json:"running"`
	Live      bool       `json:"live"`
	Routed    bool       `json:"routed,omitempty"`
	StopsAt   *time.Time `json:"stops_at,omitempty"`
	Tabs      []Tab      `json:"tabs,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Detail    string     `json:"detail,omitempty"`
}

func (m *Manager) Availability(context.Context) map[Kind]bool {
	return map[Kind]bool{Personal: m.Available(Personal), Testing: m.Available(Testing)}
}

func (m *Manager) Status(ctx context.Context, a cliowner.Account) (map[Kind]State, error) {
	if err := m.allowed(a); err != nil {
		return nil, err
	}
	out := map[Kind]State{}
	for _, kind := range []Kind{Personal, Testing} {
		st := State{Available: m.Available(kind)}
		m.mu.Lock()
		s := m.sessions[key{a.Identity, kind}]
		var inst *instance
		if s != nil && !s.ending && isClosed(s.ready) && s.err == nil {
			st.Running, st.Live, st.Routed, inst = true, s.live > 0, s.route != nil, s.inst
			if s.live == 0 {
				at := s.lastUse.Add(m.idleFor(kind))
				st.StopsAt = &at
			}
		}
		m.mu.Unlock()
		if inst != nil {
			tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			st.Tabs, _ = inst.tabs(tctx)
			cancel()
		}
		out[kind] = st
	}
	return out, nil
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (m *Manager) Start(ctx context.Context, a cliowner.Account, kind Kind, opts ...StartOption) error {
	if !kind.Valid() {
		return badf("browser must be %q or %q", Personal, Testing)
	}
	want, err := routeOf(opts)
	if err != nil {
		return err
	}
	_, err = m.session(ctx, a, kind, true, want)
	return err
}

func (m *Manager) RouteUID(ctx context.Context, a cliowner.Account) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !a.Valid() {
		return 0, badf("invalid account")
	}
	if err := m.allowed(a); err != nil {
		return 0, err
	}
	rh, ok := m.cfg.Host.(routeHost)
	if !ok {
		return 0, ErrRouteUnavailable
	}
	return rh.RouteUID(a)
}

func (m *Manager) Stop(_ context.Context, a cliowner.Account, kind Kind) error {
	if !kind.Valid() {
		return badf("browser must be %q or %q", Personal, Testing)
	}
	k := key{a.Identity, kind}
	m.mu.Lock()
	wait := slices.Clone(m.stopping[k])
	if s := m.sessions[k]; s != nil {
		m.endLocked(s)
		wait = append(wait, s)
	}
	m.mu.Unlock()
	for _, s := range wait {
		<-s.ended
	}
	return nil
}

func (m *Manager) Forget(ctx context.Context, a cliowner.Account) error {
	if a.User <= 0 || (a.Identity != "" && !cliowner.IsIdentity(a.Identity)) {
		return badf("invalid account")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.Identity != "" && m.cfg.Fence != nil {
		return m.cfg.Fence(ctx, a, func() error { return m.forget(ctx, a) })
	}
	return m.forget(ctx, a)
}

func (m *Manager) forget(ctx context.Context, a cliowner.Account) error {
	if a.Identity != "" {
		if err := m.stopAll(ctx, a, true); err != nil {
			return err
		}
	}
	if m.cfg.Host == nil {
		return nil
	}
	if err := m.cfg.Host.Purge(a); err != nil {
		return fmt.Errorf("removing the browser files: %w", err)
	}
	return nil
}

func (m *Manager) StopAll(ctx context.Context, a cliowner.Account) error {
	if !a.Valid() {
		return badf("invalid account")
	}
	return m.stopAll(ctx, a, false)
}

func (m *Manager) Unforget(again func(identity string) bool, before time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, at := range m.forgotten {
		if at.Before(before) && again(id) {
			delete(m.forgotten, id)
		}
	}
}

func (m *Manager) stopAll(ctx context.Context, a cliowner.Account, forget bool) error {
	m.mu.Lock()
	if forget {
		m.forgotten[a.Identity] = time.Now()
	}
	var wait []*session
	var conns []*liveConn
	for _, kind := range []Kind{Personal, Testing} {
		k := key{a.Identity, kind}
		wait = append(wait, m.stopping[k]...)
		if s := m.sessions[k]; s != nil {
			for c := range s.conns {
				conns = append(conns, c)
			}
			m.endLocked(s)
			wait = append(wait, s)
		}
	}
	m.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	for _, s := range wait {
		select {
		case <-s.ended:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (m *Manager) Do(ctx context.Context, acct cliowner.Account, a Action, opts ...StartOption) (Result, error) {
	if err := a.Check(); err != nil {
		return Result{}, err
	}
	want, err := routeOf(opts)
	if err != nil {
		return Result{}, err
	}
	if m.Own().CoversURL(a.URL) {
		return Result{}, ErrOwnServer
	}
	s, err := m.session(ctx, acct, a.Browser, a.Op != OpTabs, want)
	if errors.Is(err, ErrNotRunning) && a.Op == OpTabs {
		return Result{Tabs: []Tab{}}, nil
	}
	if err != nil {
		return Result{}, err
	}
	res, err := s.inst.do(ctx, a)
	m.touch(s)
	if errors.Is(err, errPipeClosed) {
		return Result{}, errors.New("the browser stopped: try again")
	}
	if m.endedOnOwn(ctx, s.inst, a, res, err) {
		return Result{}, ErrOwnServer
	}
	return res, err
}

func (m *Manager) endedOnOwn(ctx context.Context, inst *instance, a Action, res Result, err error) bool {
	own := m.Own()
	switch {
	case len(own) == 0 || a.Op == OpClose:
		return false
	case res.Tab != nil:
		return own.CoversURL(res.Tab.URL)
	case err == nil || a.Tab == "":
		return false
	}
	tab, err := inst.info(ctx, a.Tab)
	return err == nil && own.CoversURL(tab.URL)
}

const MaxLive = 4

func (m *Manager) OpenLive(ctx context.Context, a cliowner.Account, opts ...StartOption) (io.ReadWriteCloser, error) {
	if m.managed != nil {
		return nil, ErrNoLiveView
	}
	want, err := routeOf(opts)
	if err != nil {
		return nil, err
	}
	s, err := m.session(ctx, a, Personal, false, want)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if s.live >= MaxLive {
		m.mu.Unlock()
		return nil, ErrTooManyLive
	}
	s.live++
	s.lastUse = m.now()
	m.mu.Unlock()
	dialCtx, cancelDial := context.WithCancel(ctx)
	dialed := make(chan struct{})
	go func() {
		select {
		case <-s.gone:
			cancelDial()
		case <-dialed:
		}
	}()
	conn, err := m.cfg.Host.DialVNC(dialCtx, a)
	close(dialed)
	if err != nil {
		cancelDial()
		m.mu.Lock()
		s.live--
		m.mu.Unlock()
		return nil, fmt.Errorf("the live view: %w", err)
	}
	lc := &liveConn{ReadWriteCloser: conn, closed: make(chan struct{})}
	lc.release = func() {
		cancelDial()
		m.mu.Lock()
		s.live--
		delete(s.conns, lc)
		s.lastUse = m.now()
		m.mu.Unlock()
	}
	m.mu.Lock()
	if s.ending {
		m.mu.Unlock()
		_ = lc.Close()
		return nil, ErrNotRunning
	}
	if s.conns == nil {
		s.conns = map[*liveConn]struct{}{}
	}
	s.conns[lc] = struct{}{}
	m.mu.Unlock()
	return lc, nil
}

type liveConn struct {
	io.ReadWriteCloser
	once    sync.Once
	release func()
	closed  chan struct{}
}

func (c *liveConn) Done() <-chan struct{} { return c.closed }

func (c *liveConn) Close() error {
	c.once.Do(func() {
		c.release()
		close(c.closed)
	})
	return c.ReadWriteCloser.Close()
}

func (m *Manager) Occupancy() (running, limit int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions), m.cfg.Max
}

func (m *Manager) Open() []Kind {
	m.mu.Lock()
	defer m.mu.Unlock()
	var open []Kind
	for k, s := range m.sessions {
		if !s.ending && s.err == nil {
			open = append(open, k.kind)
		}
	}
	return open
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.stopTick)
	var all []*session
	for _, s := range m.sessions {
		m.endLocked(s)
		all = append(all, s)
	}
	m.mu.Unlock()
	for _, s := range all {
		<-s.ended
	}
	m.wg.Wait()
}

func (m *Manager) touch(s *session) {
	m.mu.Lock()
	s.lastUse = m.now()
	m.mu.Unlock()
}

func (m *Manager) session(ctx context.Context, a cliowner.Account, kind Kind, start bool, want *routeWant) (*session, error) {
	if !a.Valid() {
		return nil, badf("invalid account")
	}
	if want != nil && kind != Personal {
		return nil, badf("only the %s browser can be routed", Personal)
	}
	if want != nil && !m.RouteAvailable() {
		return nil, ErrRouteUnavailable
	}
	k := key{a.Identity, kind}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrClosed
	}
	if _, gone := m.forgotten[a.Identity]; gone {
		m.mu.Unlock()
		return nil, ErrAccountClosing
	}
	if err := m.allowed(a); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	s := m.sessions[k]
	if s != nil && m.managed != nil && !m.Available(kind) {
		m.mu.Unlock()
		return nil, ErrUnavailable
	}
	if s != nil && !sameRoute(s.route, want) {
		if !start {
			m.mu.Unlock()
			return nil, ErrRouteChanged
		}
		s.superseded = true
		m.endLocked(s)
		s = nil
	}
	if s == nil {
		if !start {
			m.mu.Unlock()
			return nil, ErrNotRunning
		}
		if !m.Available(kind) {
			m.mu.Unlock()
			return nil, ErrUnavailable
		}
		if len(m.sessions) >= m.cfg.Max && !m.evictLocked() {
			m.mu.Unlock()
			return nil, ErrBusy
		}
		s = &session{key: k, acct: a, ready: make(chan struct{}), ended: make(chan struct{}), gone: make(chan struct{}), lastUse: m.now(), route: want}
		var startCtx context.Context
		startCtx, s.cancel = context.WithTimeout(context.Background(), m.startBudget())
		m.sessions[k] = s
		prev := append([]*session(nil), m.stopping[k]...)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.launch(startCtx, s, prev)
		}()
	}
	s.lastUse = m.now()
	m.mu.Unlock()
	select {
	case <-s.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	m.mu.Lock()
	if s.route != nil && s.err == nil && isClosed(s.routeExit()) {
		m.endLocked(s)
	}
	superseded, ending := s.superseded, s.ending
	m.mu.Unlock()
	if superseded {
		return nil, ErrRouteChanged
	}
	if s.route != nil && (s.err != nil || ending) {
		select {
		case <-s.ended:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	if s.route != nil && ending {
		if start {
			return nil, errRoutedStart
		}
		return nil, ErrNotRunning
	}
	return s, nil
}

func (m *Manager) evictLocked() bool {
	var lru *session
	for _, s := range m.sessions {
		if s.live == 0 && !s.ending && isClosed(s.ready) && (lru == nil || s.lastUse.Before(lru.lastUse)) {
			lru = s
		}
	}
	if lru == nil {
		return false
	}
	slog.Info("browser: stopping the least recently used browser to make room", "user", lru.acct.User, "browser", lru.key.kind)
	m.endLocked(lru)
	return true
}

func (m *Manager) endLocked(s *session) {
	if s.ending {
		return
	}
	s.ending = true
	close(s.gone)
	if s.cancel != nil {
		s.cancel()
	}
	if m.sessions[s.key] == s {
		delete(m.sessions, s.key)
	}
	m.stopping[s.key] = append(m.stopping[s.key], s)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		<-s.ready
		m.stop(s)
		m.mu.Lock()
		m.stopping[s.key] = slices.DeleteFunc(m.stopping[s.key], func(x *session) bool { return x == s })
		if len(m.stopping[s.key]) == 0 {
			delete(m.stopping, s.key)
		}
		m.mu.Unlock()
	}()
}

func (m *Manager) idleLoop() {
	defer m.wg.Done()
	t := time.NewTicker(m.cfg.Tick)
	defer t.Stop()
	for {
		select {
		case <-m.stopTick:
			return
		case <-t.C:
			m.sweep(m.now())
		}
	}
}

func (m *Manager) sweep(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.live == 0 && isClosed(s.ready) && now.Sub(s.lastUse) >= m.idleFor(s.key.kind) {
			slog.Info("browser: stopping an idle browser", "user", s.acct.User, "browser", s.key.kind)
			m.endLocked(s)
		}
	}
}

func (m *Manager) launch(ctx context.Context, s *session, prev []*session) {
	defer s.cancel()
	var err error
	for _, p := range prev {
		select {
		case <-p.ended:
		case <-ctx.Done():
			err = errors.New("the browser before it didn't stop in time")
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = m.start(ctx, s)
	}
	if err != nil {
		slog.Warn("browser: could not start", "user", s.acct.User, "browser", s.key.kind, "err", err)
		s.err = fmt.Errorf("the browser could not start: %w", err)
		if s.route != nil {
			s.err = errRoutedStart
		}
		m.mu.Lock()
		m.endLocked(s)
		failedStartRegistered()
		close(s.ready)
		m.mu.Unlock()
		return
	}
	close(s.ready)
	go func() {
		select {
		case <-s.inst.cdp.Done():
		case <-s.routeExit():
		case <-s.leader:
		case <-s.ended:
			return
		}
		m.mu.Lock()
		if !s.ending {
			slog.Warn("browser: it exited on its own", "user", s.acct.User, "browser", s.key.kind)
		}
		m.endLocked(s)
		m.mu.Unlock()
	}()
}

func (m *Manager) start(ctx context.Context, s *session) error {
	if m.managed != nil {
		client, browser, err := m.managed.open(ctx, s.acct, s.key.kind)
		if err != nil {
			return err
		}
		s.inst, s.browser = newInstance(s.key.kind, client), browser
		return nil
	}
	h, acct := m.cfg.Host, s.acct
	spec := ProcSpec{Program: Chromium, Kind: s.key.kind, NoSandbox: m.cfg.NoSandbox, Own: m.Own()}
	var guard *Guard
	if m.desk != nil && m.cfg.Filter != nil {
		rules := *m.cfg.Filter
		rules.own = m.Own
		f, ferr := StartFilter(rules)
		if ferr != nil {
			return fmt.Errorf("starting the network filter: %w", ferr)
		}
		s.closers = append(s.closers, f)
		guard = NewGuard(f)
		spec.NetFlags = f.ChromeFlags()
	}
	display, port := 0, 0
	var link *routeLink
	if s.route != nil {
		var err error
		if link, err = m.startRoute(s); err != nil {
			return fmt.Errorf("starting the route: %w", err)
		}
		defer link.close()
		port = link.port
	}
	if s.key.kind == Personal && m.desk == nil {
		r, w, err := os.Pipe()
		if err != nil {
			return err
		}
		err = m.add(s, h, acct, ProcSpec{Program: Xvfb, Kind: Personal}, w)
		w.Close()
		if err != nil {
			r.Close()
			return fmt.Errorf("starting Xvfb: %w", err)
		}
		display, err = readLineWithin(ctx, r, s.waits[len(s.waits)-1])
		r.Close()
		if err != nil {
			return fmt.Errorf("starting Xvfb: %w", err)
		}
	}
	cmdR, cmdW, err := os.Pipe()
	if err != nil {
		return err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		cmdR.Close()
		cmdW.Close()
		return err
	}
	spec.Display, spec.ProxyPort = display, port
	err = m.add(s, h, acct, spec, cmdR, outW)
	cmdR.Close()
	outW.Close()
	if err != nil {
		cmdW.Close()
		outR.Close()
		return fmt.Errorf("starting Chromium: %w", err)
	}
	s.chromium = s.procs[len(s.procs)-1]
	s.leader = s.waits[len(s.waits)-1]
	var c *cdp
	if guard != nil {
		c = guard.Connect(cmdW, outR)
	} else {
		c = newCDP(cmdW, outR)
	}
	s.inst = newInstance(s.key.kind, c)
	if link != nil {
		if err := link.handOff(ctx, s.chromium.Process.Pid, s.routeExit()); err != nil {
			return err
		}
	}
	if err := c.Call(ctx, "", "Browser.getVersion", nil, nil); err != nil {
		return fmt.Errorf("the browser didn't answer: %w", err)
	}
	if guard != nil {
		if err := guard.Install(ctx); err != nil {
			return fmt.Errorf("the network guard: %w", err)
		}
	}
	if m.desk != nil {
		return m.setDownloads(ctx, s)
	}
	if s.key.kind == Personal {
		if err := m.add(s, h, acct, ProcSpec{Program: X11vnc, Kind: Personal, Display: display}); err != nil {
			return fmt.Errorf("starting x11vnc: %w", err)
		}
	}
	return nil
}

func (m *Manager) setDownloads(ctx context.Context, s *session) error {
	dir, err := m.desk.DownloadDir(s.key.kind)
	if err != nil {
		return fmt.Errorf("the downloads' folder: %w", err)
	}
	params := map[string]any{"behavior": "allow", "downloadPath": dir}
	if err := s.inst.cdp.Call(ctx, "", "Browser.setDownloadBehavior", params, nil); err != nil {
		return fmt.Errorf("setting the downloads' folder: %w", err)
	}
	return nil
}

func (m *Manager) add(s *session, h Host, acct cliowner.Account, spec ProcSpec, extra ...*os.File) error {
	cmd, err := h.Start(acct, spec, extra)
	if err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	s.procs = append(s.procs, cmd)
	s.waits = append(s.waits, exited)
	return nil
}

func readLineWithin(ctx context.Context, r *os.File, exited <-chan struct{}) (int, error) {
	type line struct {
		s   string
		err error
	}
	got := make(chan line, 1)
	go func() {
		s, err := bufio.NewReader(r).ReadString('\n')
		got <- line{s, err}
	}()
	select {
	case l := <-got:
		if l.err != nil && l.s == "" {
			return 0, errors.New("it exited without a display")
		}
		return readDisplay(l.s)
	case <-exited:
		return 0, errors.New("it exited")
	case <-ctx.Done():
		r.Close()
		return 0, errors.New("it didn't start in time")
	}
}

var failedStartRegistered = func() {}

func (m *Manager) stop(s *session) {
	defer close(s.ended)
	if s.browser != nil {
		_ = s.browser.Close()
		return
	}
	m.mu.Lock()
	conns := make([]*liveConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	whole := m.desk != nil || s.route != nil
	if s.inst != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = s.inst.cdp.Call(ctx, "", "Browser.close", nil, nil)
		cancel()
		_ = s.inst.cdp.Close()
	}
	for i := len(s.procs) - 1; i >= 0; i-- {
		var wait time.Duration
		if s.procs[i] == s.chromium {
			wait = m.cfg.StopGrace / 2
		}
		var leaderGone func()
		if m.desk != nil && s.procs[i] == s.chromium {
			pgid := s.procs[i].Process.Pid
			leaderGone = func() { m.desk.LeaderGone(s.key.kind, pgid) }
		}
		stopGroup(s.procs[i], s.waits[i], wait, m.cfg.StopGrace, whole, leaderGone)
	}
	for _, c := range s.closers {
		_ = c.Close()
	}
	switch {
	case m.desk != nil:
		if s.chromium != nil {
			m.desk.Stopped(s.key.kind, s.chromium.Process.Pid)
		}
	case s.key.kind == Testing && m.cfg.Host != nil:
		if err := m.cfg.Host.Clean(s.acct); err != nil {
			slog.Warn("browser: removing the testing profile", "user", s.acct.User, "err", err)
		}
	}
}

func stopGroup(cmd *exec.Cmd, exited <-chan struct{}, wait, grace time.Duration, whole bool, leaderGone func()) {
	pgid := cmd.Process.Pid
	running := func() bool {
		select {
		case <-exited:
			return false
		default:
			return true
		}
	}
	if whole {
		defer func() {
			if leaderGone != nil && !running() {
				leaderGone()
			}
			reapWholeGroup(pgid, grace)
		}()
	}
	select {
	case <-exited:
		return
	case <-time.After(wait):
	}
	if running() {
		_ = signalGroup(pgid, sigTerm)
	}
	select {
	case <-exited:
		return
	case <-time.After(grace):
	}
	if running() {
		_ = signalGroup(pgid, sigKill)
	}
	<-exited
}

func reapWholeGroup(pgid int, grace time.Duration) {
	switch groupStateOf(pgid) {
	case groupGone:
		return
	case groupEnding, groupUnknown:
		waitGroupEnded(pgid, grace)
		return
	}
	_ = sendSignal(pgid, sigTerm)
	if !waitGroupEnded(pgid, grace) {
		_ = sendSignal(pgid, sigKill)
		waitGroupEnded(pgid, killWait)
	}
}

type verifyingHost interface{ VerifyAllowance() time.Duration }

func (m *Manager) startBudget() time.Duration {
	if h, ok := m.cfg.Host.(verifyingHost); ok {
		return m.cfg.StartTimeout + h.VerifyAllowance()
	}
	return m.cfg.StartTimeout
}
