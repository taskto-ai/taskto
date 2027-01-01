package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db/dbguard"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/toolapproval"
	"taskto.ai/taskto/internal/unattended"
	"taskto.ai/taskto/internal/usage"
)

type Mode string

const (
	Off         Mode = ""
	Local       Mode = "local"
	LocalUnsafe Mode = "local-unsafe"
	Container   Mode = "container"
)

func ParseMode(s string) (Mode, error) {
	switch s {
	case "", "off":
		return Off, nil
	case "local":
		return Local, nil
	case "local-unsafe":
		return LocalUnsafe, nil
	case "container":
		return Container, nil
	}
	return Off, errors.New("cli workers: unknown mode " + s)
}

type Worker interface {
	Available(cli cliworker.CLI) bool
	StartLogin(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error)
	LoginInfo(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error)
	SubmitLoginCode(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot, code string) error
	CancelLogin(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) error
	Status(ctx context.Context, a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.AuthStatus, error)
	Logout(ctx context.Context, a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) error
	Forget(ctx context.Context, a cliowner.Account) error
	Reconcile(ctx context.Context, census cliworker.Census) error
	Authority(ctx context.Context) (cliworker.Authority, error)

	StartTurn(spec cliworker.TurnSpec) (t Turn, attached bool, err error)
	FindTurn(a cliowner.Account, id string) (Turn, error)
	StopTurn(a cliowner.Account, id string) error
	Mark(ctx context.Context) (cliworker.Mark, error)
	BeginTurn(ctx context.Context, a cliowner.Account, id string, launch int, m cliworker.Mark) error
	AllowQuestion(ctx context.Context, a cliowner.Account, id, question string, m cliworker.Mark) error
	EndTurn(ctx context.Context, a cliowner.Account, id string) (cliworker.TurnEnd, error)
	KnownTurns(ctx context.Context) ([]cliworker.KnownTurn, error)

	Permissions(ctx context.Context, a cliowner.Account, conversation int64) ([]cliworker.PermissionRequest, error)
	Answer(ctx context.Context, a cliowner.Account, conversation int64, id string, allow bool) error
}

func RecordWorker(ctx context.Context, sqlDB *sql.DB, mode Mode) error {
	kind := WorkerKind(mode)
	if kind == "" {
		return nil
	}
	_, err := sqlDB.ExecContext(ctx, `INSERT INTO cli_worker_history (worker, since) VALUES (?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
		ON CONFLICT (worker) DO NOTHING`, kind)
	return err
}

func WorkerKind(mode Mode) string {
	switch mode {
	case Local, LocalUnsafe:
		return "local"
	case Container:
		return "container"
	}
	return ""
}

func (s *Service) WorkerKind() string { return WorkerKind(s.mode) }

func LocalWorker(w *cliworker.Worker) Worker { return localWorker{w} }

type localWorker struct{ *cliworker.Worker }

func (l localWorker) Authority(context.Context) (cliworker.Authority, error) {
	return l.Worker.Authority(), nil
}

func (l localWorker) StartLogin(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error) {
	login, err := l.Worker.StartLogin(a, cli, slot)
	if err != nil {
		return cliworker.LoginInfo{}, err
	}
	return login.Info(), nil
}

func (l localWorker) LoginInfo(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error) {
	login, ok := l.Login(a, cli, slot)
	if !ok {
		return cliworker.LoginInfo{}, cliworker.ErrNoLogin
	}
	return login.Info(), nil
}

func (l localWorker) CancelLogin(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) error {
	l.Worker.CancelLogin(a, cli, slot)
	return nil
}

func (l localWorker) Permissions(_ context.Context, a cliowner.Account, conversation int64) ([]cliworker.PermissionRequest, error) {
	return l.Worker.Permissions(a, conversation), nil
}

func (l localWorker) Answer(_ context.Context, a cliowner.Account, conversation int64, id string, allow bool) error {
	return l.Worker.Answer(a, conversation, id, allow)
}

func RemoteWorker(r *cliworker.Remote) Worker { return remoteWorker{r} }

type remoteWorker struct{ *cliworker.Remote }

func (r remoteWorker) Authority(ctx context.Context) (cliworker.Authority, error) {
	return r.Remote.Authority(ctx)
}

func (r remoteWorker) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	t, attached, err := r.Remote.StartTurn(spec)
	if err != nil {
		return nil, false, err
	}
	return t, attached, nil
}

func (r remoteWorker) FindTurn(a cliowner.Account, id string) (Turn, error) {
	t, err := r.Remote.FindTurn(a, id)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (r remoteWorker) LoginInfo(a cliowner.Account, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error) {
	info, err := r.Remote.LoginInfo(a, cli, slot)
	if errors.Is(err, cliworker.ErrNotFound) {
		return info, cliworker.ErrNoLogin
	}
	return info, err
}

type Service struct {
	watchPermissions func(int64, int64) func()
	terminals        *terminalHub
	waits            *conversations.Service
	assistants       AssistantPrincipals
	unattended       []unattended.Kind
	presence         func(ctx context.Context) cliworker.Presence
	awayFor          time.Duration
	awayEvery        time.Duration
	db               *sql.DB
	mode             Mode
	worker           userWorker

	reconcileMu  sync.Mutex
	attemptMu    sync.Mutex
	attempt      *reconcileAttempt
	boot         string
	identities   map[int64]string
	installation string

	mu         sync.Mutex
	watching   map[watchKey]bool
	started    map[watchKey]time.Time
	unrecorded map[watchKey]bool
	settled    map[watchKey]time.Time
	locks      map[watchKey]*sync.Mutex
	changed    chan struct{}
	wg         sync.WaitGroup
	closing    chan struct{}
	poll       time.Duration

	shared        *Shared
	upstream      http.RoundTripper
	testClient    *http.Client
	tokens        map[string]string
	proxyLimited  map[string]proxyRefusal
	ended         map[string]time.Time
	tools         atomic.Pointer[Tools]
	offlineHook   atomic.Pointer[func(ctx context.Context, user, conversation int64)]
	approvals     atomic.Bool
	toolApprovals *toolapproval.Store
	nodeSpaceGate SpaceGate
	models        ModelWriter
	switches      map[string]string
	hops          map[string]*hopClaim
	modelWait     time.Duration
	catalog       ModelCatalog
	stops         map[string]time.Time
	sending       map[string]int
	holds         map[string]*turnHold
	holdEvery     time.Duration
	holdFor       time.Duration
	admitting     turnLocks
	authorizing   turnLocks
	provisional   map[string]*budgets.Reservation
	ordinary      map[string]int
	inventoryWait time.Duration
	countWithin   time.Duration
	counted       chan struct{}
	countOnce     sync.Once
	recount       atomic.Bool
	drainEvery    time.Duration
	beginning     map[string]bool
	guidance      *conversations.Service
	gate          *conversations.Gate
	policy        agentpolicy.Gate
	budget        budgets.Gate
	files         Files
	preparedFiles map[string]cliworker.FilesSummary
	filesLive     map[int64]bool
	filesArchived map[int64]bool
	skillsSent    map[string]string
	pins          map[string]pin
	pinEnds       map[string]time.Time
	fundings      map[string]usage.Funding
	limitTurns    map[string]limitTurn
	nodes         NodeDirectory
	nodeKey       *serverkey.Key
	mintNodeTools func(nodeRow, string) (string, error)
	logins        map[watchKey]loginPin
	health        map[int64]healthEntry
	probes        map[probeKey]probe
	attempts      int64
	begun         map[watchKey]begin
	clock         func() time.Time
	reaping       bool
	reapCursor    int
	reapEvery     time.Duration

	beforeNodeSend    func()
	beforeServerStart func()
	beforeNodeAnswer  func()
	afterNodePage     func(done bool)
	afterReread       func(done bool)
}

type watchKey struct {
	user int64
	ref
}

type ref struct {
	cli  cliworker.CLI
	slot cliworker.Slot
}

const maxSlot = 9

func (r ref) handle() string {
	if r.slot == "" {
		return string(r.cli)
	}
	return string(r.cli) + "-" + string(r.slot)
}

func (r ref) number() int {
	if r.slot == "" {
		return 1
	}
	return int(r.slot[0] - '0')
}

func refOf(cli cliworker.CLI, n int) ref {
	if n <= 1 || n > maxSlot {
		return ref{cli: cli}
	}
	return ref{cli: cli, slot: cliworker.Slot(strconv.Itoa(n))}
}

func parseHandle(s string) (ref, bool) { return parseHandleOf(s, cliworker.CLI.Valid) }

func parseOpenCodeHandle(s string) (ref, bool) {
	return parseHandleOf(s, func(c cliworker.CLI) bool { return c == cliworker.OpenCode })
}

func parseHandleOf(s string, valid func(cliworker.CLI) bool) (ref, bool) {
	name, n, found := strings.Cut(s, "-")
	cli := cliworker.CLI(name)
	if !valid(cli) {
		return ref{}, false
	}
	if !found {
		return ref{cli: cli}, true
	}
	if len(n) != 1 || n[0] < '2' || n[0] > '0'+maxSlot {
		return ref{}, false
	}
	return ref{cli: cli, slot: cliworker.Slot(n)}, true
}

func New(sqlDB *sql.DB, mode Mode, worker Worker) *Service {
	if mode == Off {
		worker = nil
	}
	s := &Service{db: sqlDB, mode: mode, boot: newBoot(), identities: map[int64]string{}, watching: map[watchKey]bool{}, started: map[watchKey]time.Time{}, unrecorded: map[watchKey]bool{}, settled: map[watchKey]time.Time{}, locks: map[watchKey]*sync.Mutex{}, changed: make(chan struct{}), closing: make(chan struct{}), poll: time.Second, ended: map[string]time.Time{}, tokens: map[string]string{}, switches: map[string]string{}, hops: map[string]*hopClaim{}, modelWait: modelWriteTimeout, stops: map[string]time.Time{}, pins: map[string]pin{}, pinEnds: map[string]time.Time{}, fundings: map[string]usage.Funding{}, logins: map[watchKey]loginPin{}, begun: map[watchKey]begin{}, health: map[int64]healthEntry{}, probes: map[probeKey]probe{}, clock: time.Now, reapEvery: reapEvery, holds: map[string]*turnHold{}, provisional: map[string]*budgets.Reservation{}, ordinary: map[string]int{}, inventoryWait: inventoryWait, countWithin: countWithin, holdEvery: holdEvery, holdFor: holdFor, counted: make(chan struct{}), drainEvery: drainEvery, awayFor: awayFor, awayEvery: awayEvery, beginning: map[string]bool{}}
	if worker != nil {
		s.worker = accountWorker{w: worker, s: s}
	}
	return s
}

func (s *Service) TurnOccupancy(ctx context.Context) (cliworker.Occupancy, bool, error) {
	if s == nil || s.worker == nil {
		return cliworker.Occupancy{}, false, nil
	}
	aw, ok := s.worker.(accountWorker)
	if !ok {
		return cliworker.Occupancy{}, false, nil
	}
	switch w := aw.w.(type) {
	case interface{ Occupancy() cliworker.Occupancy }:
		return w.Occupancy(), true, nil
	case interface {
		Occupancy(context.Context) (cliworker.Occupancy, error)
	}:
		o, err := w.Occupancy(ctx)
		return o, true, err
	}
	return cliworker.Occupancy{}, false, nil
}

func (s *Service) Mode() string {
	if s.mode == Off {
		return "off"
	}
	return string(s.mode)
}

var offerOrder = []cliworker.CLI{cliworker.OpenCode, cliworker.Claude, cliworker.Codex, cliworker.Grok, cliworker.Antigravity}

func (s *Service) containerOnly(cli cliworker.CLI) bool {
	return cli.NeedsContainer() && s.mode != Container
}

func (s *Service) Providers() []providers.CLIProvider {
	list, err := s.providerList(context.Background())
	if err != nil {
		slog.Warn("cli worker: unreachable", "err", err)
	}
	return list
}

func (s *Service) providerList(ctx context.Context) ([]providers.CLIProvider, error) {
	if s.worker == nil {
		return nil, nil
	}
	var out []providers.CLIProvider
	set, err := s.worker.availabilityMap(ctx)
	for _, cli := range offerOrder {
		if s.containerOnly(cli) || (cli.NeedsContainer() || s.nodes == nil) && !set[cli] {
			continue
		}
		p := providers.CLIProvider{CLI: string(cli), Name: cli.Name()}
		for _, m := range Models[cli] {
			name := m
			if m == "default" {
				name = cli.Name() + " (its default model)"
			}
			p.Models = append(p.Models, providers.ModelChoice{ID: m, Name: name, Effort: cli.SupportsEffort()})
		}
		out = append(out, p)
	}
	return out, err
}

func (s *Service) WatchProviders(ctx context.Context, syncCLI func(context.Context, []providers.CLIProvider) error) {
	if s.mode != Container || s.worker == nil {
		return
	}
	delay := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		list, err := s.providerList(ctx)
		if err != nil {
			delay = time.Second
			continue
		}
		delay = 10 * time.Second
		if err := syncCLI(ctx, list); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "cli worker: updating the agent models failed, retrying", "err", err)
			delay = time.Second
		}
	}
}

func (s *Service) Forget(ctx context.Context, user int64) error {
	if s.worker == nil {
		return ErrOff
	}
	err := s.worker.Forget(ctx, user)
	if errors.Is(err, cliowner.ErrAuthorityLost) {
		slog.Error("cliaccounts: the CLI worker refuses deletions until an operator hands it over to this server (taskto cli-worker trust-server, docs/cli-workers.md)", "boot", s.boot)
	}
	if err != nil {
		return fmt.Errorf("removing the CLI worker's files of user %d: %w", user, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range []map[watchKey]time.Time{s.started, s.settled} {
		for k := range m {
			if k.user == user {
				delete(m, k)
			}
		}
	}
	for k := range s.watching {
		if k.user == user {
			delete(s.watching, k)
		}
	}
	return nil
}

func (s *Service) ReconcileForgotten(ctx context.Context) error {
	if s.worker == nil {
		return nil
	}
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	inst, err := s.Installation(ctx)
	if err != nil {
		return err
	}
	census := cliworker.Census{Before: time.Now(), Owners: map[int64]string{}, Boot: s.boot, Installation: inst}
	rows, err := s.db.QueryContext(ctx, `SELECT id, cli_identity FROM users
		WHERE id NOT IN (SELECT user_id FROM account_deletions WHERE purge_started_at IS NOT NULL)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var identity string
		if err := rows.Scan(&id, &identity); err != nil {
			return err
		}
		census.Owners[id] = identity
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	return s.worker.Reconcile(ctx, census)
}

const reconcileTimeout = 2 * time.Minute

const reconcileWarnEvery = 10

func (s *Service) StartReconcile() {
	if s.worker == nil {
		return
	}
	inst, _ := s.Installation(context.Background())
	slog.Info("cliaccounts: this server's boot and installation, for the CLI worker", "boot", s.boot, "installation", inst)
	try := func() error {
		a := s.startAttempt()
		<-a.done
		return a.err
	}
	stale := func(err error) bool {
		if errors.Is(err, cliworker.ErrStaleBoot) {
			slog.Error("cliaccounts: the CLI worker has heard from a later start of the server: this server's census is ignored; is an older server still running?")
			return true
		}
		return false
	}
	err := try()
	if err == nil || stale(err) {
		return
	}
	warn := func(tries int, err error) {
		slog.Warn("cliaccounts: telling the CLI worker which users exist failed; trying again", "tries", tries, "err", err)
	}
	warn(1, err)
	s.mu.Lock()
	select {
	case <-s.closing:
		s.mu.Unlock()
		return
	default:
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		delay := time.Second
		for tries := 2; ; tries++ {
			select {
			case <-s.closing:
				return
			case <-time.After(delay):
			}
			err := try()
			if err == nil {
				slog.Info("cliaccounts: the CLI worker was told which users exist", "tries", tries)
				return
			}
			if stale(err) {
				return
			}
			if tries%reconcileWarnEvery == 0 {
				warn(tries, err)
			}
			delay = min(delay*2, 30*time.Second)
		}
	}()
}

func (s *Service) Close() {
	s.mu.Lock()
	select {
	case <-s.closing:
	default:
		close(s.closing)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

var ErrOff = errors.New("CLI workers are off on this server")

var ErrNoBoundary = errors.New("CLI workers run in local mode on this server, with no OS boundary between users, " +
	"so they are allowed only while the server has a single user; an operator can run the CLI worker container instead (docs/cli-workers.md)")

func (s *Service) Usable(ctx context.Context) error {
	dbguard.WillConnect()
	switch s.mode {
	case Off:
		return ErrOff
	case LocalUnsafe, Container:
		return nil
	}
	var users int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		return err
	}
	if users > 1 {
		return ErrNoBoundary
	}
	return nil
}

type State string

const (
	Connected    State = "connected"
	Reconnect    State = "reconnect"
	Disconnected State = "disconnected"
)

type Account struct {
	Selection  string               `json:"selection,omitempty"`
	ID         string               `json:"id"`
	CLI        cliworker.CLI        `json:"cli"`
	Slot       int                  `json:"slot"`
	Label      string               `json:"label"`
	Name       string               `json:"name"`
	Available  bool                 `json:"available"`
	State      State                `json:"state"`
	AuthMethod string               `json:"auth_method"`
	Limits     []cliworker.Limit    `json:"limits" apitypes:"nonnull"`
	LimitsAt   *string              `json:"limits_at"`
	Login      *cliworker.LoginInfo `json:"login"`
	NodeID     *int64               `json:"node_id"`
	NodeName   string               `json:"node_name"`
	NodeOnline bool                 `json:"node_online"`
}

type row struct {
	waitLogin  int64
	id         int64
	ref        ref
	label      string
	state      State
	authMethod string
	limits     sql.NullString
	limitsAt   sql.NullString
	createdAt  string
	node       int64
	generation int64
}

const pinRetention = 30 * time.Minute

type pin struct{ account, generation int64 }

func (r row) pin() pin { return pin{r.id, r.generation} }

type NodeDirectory interface {
	Online(node int64) bool
	AsksAlways(node int64) bool
}

func (s *Service) SetNodes(d NodeDirectory) { s.nodes = d }

func (s *Service) Placing() bool { return s.nodes != nil }

func (s *Service) Reaping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reaping
}

const rowColumns = `id, cli, slot, label, state, auth_method, limits, limits_at, shared_account_id, created_at, node_id, generation, wait_login`

func scanRow(sc interface{ Scan(...any) error }) (row, error) {
	var r row
	var cli string
	var slot, shared, node sql.NullInt64
	err := sc.Scan(&r.id, &cli, &slot, &r.label, &r.state, &r.authMethod, &r.limits, &r.limitsAt, &shared, &r.createdAt, &node, &r.generation, &r.waitLogin)
	r.ref = refOf(cliworker.CLI(cli), int(slot.Int64))
	r.node = node.Int64
	if shared.Valid {
		r.ref.slot = sharedSlot(shared.Int64)
	}
	return r, err
}

func (s *Service) nodeView(ctx context.Context, user int64, a Account, node int64) (Account, error) {
	if node == 0 {
		return a, nil
	}
	var id int64
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT n.id, n.name FROM nodes n JOIN users u ON u.id = n.user_id AND u.cli_identity = n.identity
		WHERE n.id = ? AND n.user_id = ? AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL`, node, user).Scan(&id, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	a.NodeID, a.NodeName = &id, name
	a.NodeOnline = s.nodes != nil && s.nodes.Online(id)
	return a, nil
}

func (s *Service) load(ctx context.Context, user int64, a ref) (row, bool, error) {
	r, err := scanRow(s.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ?`,
		user, string(a.cli), a.number()))
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, false, nil
	}
	return r, err == nil, err
}

func (s *Service) own(ctx context.Context, user int64, cli cliworker.CLI) ([]row, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts
		WHERE user_id = ? AND slot IS NOT NULL AND ((? = '' AND cli <> 'opencode') OR cli = ?) ORDER BY cli, slot`, user, string(cli), string(cli))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) account(ctx context.Context, user int64, a ref) (Account, error) {
	out := unsavedAccount(a)
	t, err := s.loginTarget(ctx, user, a)
	if err != nil {
		return Account{}, err
	}
	if t.node != 0 {
		return s.computerAccount(ctx, user, a, out, t)
	}
	if s.worker != nil && a.cli == cliworker.OpenCode {
		available, err := s.openCodeInstalled()
		if err != nil {
			return Account{}, err
		}
		out.Available = available
	} else if s.worker != nil {
		available, err := s.cliAvailable(ctx, a.cli)
		if err != nil {
			return Account{}, err
		}
		out.Available = available
		info, ok, err := s.worker.LoginInfo(user, a.cli, a.slot)
		if err != nil {
			return Account{}, fmt.Errorf("%w: %w", ErrNotReady, err)
		}
		if ok {
			if err := s.settle(ctx, user, info, false); err != nil {
				return Account{}, err
			}
			out.Login = &info
		}
	}
	r, ok, err := s.load(ctx, user, a)
	if err != nil || !ok {
		return out, err
	}
	return r.fill(out), nil
}

func (r row) fill(a Account) Account {
	a.Selection = r.selection()
	a.Label, a.State, a.AuthMethod = r.label, r.state, r.authMethod
	if r.limits.Valid {
		_ = json.Unmarshal([]byte(r.limits.String), &a.Limits)
	}
	if a.Limits == nil {
		a.Limits = []cliworker.Limit{}
	}
	if r.limitsAt.Valid {
		a.LimitsAt = &r.limitsAt.String
	}
	return a
}

func (s *Service) settle(ctx context.Context, user int64, info cliworker.LoginInfo, status bool) error {
	if info.State != cliworker.LoginConnected {
		return nil
	}
	a := ref{info.CLI, info.Slot}
	key := watchKey{user, a}
	method := ""
	if status && s.worker != nil {
		if st, err := s.worker.Status(ctx, user, a.cli, a.slot); err == nil && st.LoggedIn {
			method = st.Method
		}
	}
	unlock := s.lockAccount(key)
	defer unlock()
	if s.pinOf(key).node != 0 {
		return nil
	}
	s.mu.Lock()
	done := s.settled[key].Equal(info.StartedAt)
	s.mu.Unlock()
	if done {
		if method != "" {
			return s.setMethod(ctx, user, a, method)
		}
		return nil
	}
	if err := s.setConnected(ctx, user, a, method); err != nil {
		return err
	}
	s.mu.Lock()
	s.settled[key] = info.StartedAt
	s.mu.Unlock()
	slog.InfoContext(ctx, "cli account connected", "user", user, "account", a.handle())
	return nil
}

func (s *Service) settledAt(key watchKey) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settled[key]
}

func (s *Service) setConnectedIfKnown(ctx context.Context, p pin, node int64, method string, connected *audit.Event) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var before string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM cli_accounts WHERE id = ? AND generation = ?`, p.account, p.generation).Scan(&before); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE cli_accounts SET state = 'connected',
		limits = CASE WHEN state = 'connected' THEN limits END,
		limits_at = CASE WHEN state = 'connected' THEN limits_at END,
		auth_method = CASE WHEN ? = '' THEN auth_method ELSE ? END,
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE id = ? AND generation = ? AND node_id IS ? AND `+rowOnLiveNode, method, method, p.account, p.generation, sql.NullInt64{Int64: node, Valid: node != 0})
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 && connected != nil && before != string(Connected) {
		if err := audit.Record(ctx, tx, *connected); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notifyChanged()
	return nil
}

func (s *Service) accountChanged() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

func (s *Service) notifyChanged() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Service) setMethod(ctx context.Context, user int64, a ref, method string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cli_accounts SET auth_method = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE user_id = ? AND cli = ? AND slot = ? AND node_id IS NULL AND state = 'connected' AND auth_method <> ?`, method, user, string(a.cli), a.number(), method)
	return err
}

func (s *Service) lockAccount(key watchKey) func() {
	s.mu.Lock()
	l := s.locks[key]
	if l == nil {
		l = &sync.Mutex{}
		s.locks[key] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (s *Service) forget(key watchKey, info cliworker.LoginInfo, ok bool) {
	if !ok {
		return
	}
	s.mu.Lock()
	s.settled[key] = info.StartedAt
	s.mu.Unlock()
}

func (s *Service) setConnected(ctx context.Context, user int64, a ref, method string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := upsertConnected(ctx, tx, user, a, method); err != nil {
		return err
	}
	if a.cli == cliworker.Antigravity {
		if err := audit.Record(ctx, tx, personalEvent(audit.CLIAccountConnected, user, a)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateLimits(watchKey{user, a})
	s.notifyChanged()
	return nil
}

func upsertConnected(ctx context.Context, x audit.Execer, user int64, a ref, method string) (int64, error) {
	res, err := x.ExecContext(ctx, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method) VALUES (?, ?, ?, 'connected', ?)
		ON CONFLICT (user_id, cli, slot) DO UPDATE SET
			state = 'connected', limits=NULL, limits_at=NULL, wait_login=wait_login+1,
			auth_method = CASE WHEN excluded.auth_method = '' THEN cli_accounts.auth_method ELSE excluded.auth_method END,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE cli_accounts.node_id IS NULL AND (cli_accounts.cli <> 'opencode' OR cli_accounts.state <> 'connected' OR (excluded.auth_method <> '' AND cli_accounts.auth_method <> excluded.auth_method))`,
		user, string(a.cli), a.number(), method)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Service) setReconnect(ctx context.Context, p pin) error {
	res, err := s.db.ExecContext(ctx, `UPDATE cli_accounts SET state = 'reconnect', updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE id = ? AND generation = ? AND state = 'connected' AND `+rowOnLiveNode, p.account, p.generation)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		slog.InfoContext(ctx, "cli account needs a new login", "account", p.account)
	}
	return nil
}

func (s *Service) recordLimits(ctx context.Context, p pin, limits []cliworker.Limit) error {
	return s.mergeLimits(ctx, "cli_accounts", []any{p.account, p.generation}, limits)
}

func (s *Service) mergeLimits(ctx context.Context, table string, key []any, limits []cliworker.Limit) error {
	if len(limits) == 0 {
		return nil
	}
	read, write := `SELECT limits, limits_at FROM cli_accounts WHERE id = ? AND generation = ? AND state='connected'`,
		`UPDATE cli_accounts SET limits = ?, limits_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ? AND generation = ?`
	switch table {
	case "cli_accounts":
	case "cli_shared_accounts":
		read, write = `SELECT limits, limits_at FROM cli_shared_accounts WHERE id = ?`,
			`UPDATE cli_shared_accounts SET limits = ?, limits_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`
	default:
		return errors.New("mergeLimits: unknown table")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var old, oldAt sql.NullString
	err = tx.QueryRowContext(ctx, read, key...).Scan(&old, &oldAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var merged []cliworker.Limit
	for _, l := range parseLimits(old) {
		if l.ObservedAt == "" {
			l.ObservedAt = oldAt.String
		}
		if l.ObservedAt != "" || l.ResetsAt != nil {
			merged = append(merged, l)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, l := range limits {
		l.ObservedAt = now
		replaced := false
		for i := range merged {
			if merged[i].Window == l.Window {
				merged[i], replaced = l, true
			}
		}
		if !replaced {
			merged = append(merged, l)
		}
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, write, append([]any{string(raw)}, key...)...); err != nil {
		return err
	}
	return tx.Commit()
}

type begin struct {
	at      time.Time
	attempt int64
}

func (s *Service) watch(user int64, a ref, attempt int64) {
	key := watchKey{user, a}
	s.mu.Lock()
	s.started[key] = time.Now()
	s.begun[key] = begin{s.clock(), attempt}
	select {
	case <-s.closing:
		s.mu.Unlock()
		return
	default:
	}
	if s.watching[key] {
		s.mu.Unlock()
		return
	}
	s.watching[key] = true
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		tick := time.NewTicker(s.poll)
		defer tick.Stop()
		for {
			select {
			case <-s.closing:
				return
			case <-tick.C:
			}
			s.mu.Lock()
			b := s.begun[key]
			s.mu.Unlock()
			if s.watchTick(user, a, b) && s.stopWatching(key, b) {
				return
			}
		}
	}()
}

func (s *Service) stopWatching(key watchKey, b begin) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.begun[key] != b {
		return false
	}
	delete(s.watching, key)
	delete(s.begun, key)
	return true
}

func (s *Service) watchTick(user int64, a ref, b begin) bool {
	t, err := s.loginTarget(context.Background(), user, a)
	if err != nil {
		return false
	}
	if t.seen.attempt != b.attempt || (t.node != 0 && (b.attempt == 0 || s.clock().Sub(b.at) >= recentLogin)) {
		return true
	}
	info, ok, err := t.api.LoginInfo(user, a.cli, a.slot)
	if err != nil {
		return false
	}
	if !ok {
		return true
	}
	if !info.State.Final() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if t.node != 0 {
		err = s.settleNode(ctx, user, a, info, t)
	} else {
		err = s.settle(ctx, user, info, true)
	}
	if err != nil {
		slog.Error("cliaccounts: recording a login", "user", user, "account", a.handle(), "err", err)
	}
	return true
}

func (s *Service) SetNodeOfflineHook(f func(ctx context.Context, user, conversation int64)) {
	s.offlineHook.Store(&f)
}

func (s *Service) nodeOffline(ctx context.Context, p conversations.Principal) {
	if f := s.offlineHook.Load(); f != nil && *f != nil {
		(*f)(ctx, p.User, p.Conversation)
	}
}
