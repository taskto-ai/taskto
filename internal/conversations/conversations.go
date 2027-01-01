package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/schedule"
)

const (
	maxParticipantPosts   = 30
	participantPostWindow = 10 * time.Minute
)

type Runtime interface {
	CreateConversationOn(ctx context.Context, model agentrt.ModelRef) (int64, error)
	CreateConversationCopy(ctx context.Context, model agentrt.ModelRef, history []agentrt.Message) (int64, error)
	CreateConversationKeyed(ctx context.Context, model agentrt.ModelRef, key string) (int64, error)
	Submit(ctx context.Context, conversation int64, in agentrt.Input) (int64, error)
	Continue(ctx context.Context, conversation int64, attempt string, revision int64, model agentrt.ModelRef, afterEntry int64, opts ...agentrt.ContinueOption) (int64, agentrt.ModelRef, error)
	Attempt(ctx context.Context, conversation int64, attempt string) (agentrt.Admission, bool, error)
	Note(ctx context.Context, conversation int64, n agentrt.NoteInput) (agentrt.NoteResult, error)
	Wait(ctx context.Context, submission int64) (agentrt.Settled, error)
	SubmissionStatus(ctx context.Context, submission int64) (agentrt.SubmissionStatus, error)
	Messages(ctx context.Context, conversation int64) ([]agentrt.Message, error)
	Model(ctx context.Context, conversation int64) (agentrt.ModelState, error)
	SetModel(ctx context.Context, conversation, revision int64, model agentrt.ModelRef) (int64, error)
	Abort(ctx context.Context, conversation int64) error
	AbortSubmission(ctx context.Context, conversation int64, target agentrt.SubmissionTarget) error
	Busy(ctx context.Context, conversation int64) (bool, error)
	ClearGuidance(ctx context.Context, conversation int64) error
	Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error)
	Watch(ctx context.Context, conversation int64) (Watch, error)
}

type Watch interface {
	Next() (agentrt.Event, error)
	Close() error
}

func Client(c *agentrt.Client) Runtime { return clientRuntime{c} }

type clientRuntime struct{ *agentrt.Client }

func (c clientRuntime) Watch(ctx context.Context, conversation int64) (Watch, error) {
	w, err := c.Client.Watch(ctx, conversation)
	if err != nil {
		return nil, err
	}
	return w, nil
}

type Agent func(ctx context.Context) (Runtime, error)

type Service struct {
	db           *sql.DB
	onArchive    func(conversation int64)
	agent        Agent
	capability   func(conversation, agentConversation int64) string
	questions    CLIQuestions
	foreground   func(int64, int64, string, int64, bool)
	longTurn     time.Duration
	models       Models
	modelFilter  providers.Filter
	accounts     AccountSelector
	loads        ComputerLoads
	language     func(r *http.Request, browser string) string
	userLanguage func(ctx context.Context, user int64) string
	userToday    func(ctx context.Context, user int64) string
	skillIndex   func(ctx context.Context, workspace, user, conversation int64) string
	fileCheck    FileCheck
	privateSpace PrivateSpaceCheck
	imageReader  ImageReader
	toolReads    func(tool string) ToolReads
	watchSession func(r *http.Request, every time.Duration) (context.Context, context.CancelFunc)

	closing    context.Context
	endStreams context.CancelFunc

	historyMu  sync.Mutex
	histories  map[int64]history
	unreadable map[int64]int

	mu         sync.Mutex
	background sync.WaitGroup
	spawnMu    sync.Mutex
	streams    map[int64]int
	viewing    map[streamViewer]map[*viewerStream]struct{}
	watchers   map[int64]map[context.Context]context.CancelFunc
	modelHolds map[int64]*modelHold
	guards     map[int64]*guard

	originGuards map[string]*originGuard

	readyWait   time.Duration
	modelWait   time.Duration
	admitLimit  time.Duration
	admitMargin time.Duration

	putBackLimit  time.Duration
	exportTimeout time.Duration
	linkWait      time.Duration
	origin        string
	heartbeat     time.Duration
	writeTimeout  time.Duration
	maxStreams    int
	listWait      time.Duration
	sharedWait    time.Duration
	excerptWait   time.Duration

	sched              *schedule.Service
	access             *access.Checker
	childAccess        *access.Checker
	childLogins        ChildLogins
	childCLICapability func(int64, int64, int64) string
	templateName       func(context.Context, *sql.Tx, string, string, bool) string
	childLook          time.Duration
	childSettle        time.Duration
	childCapability    func(int64, int64, int64) string

	assistantAccounts atomic.Pointer[auth.Service]
	assistantTurns    func(context.Context, AssistantTurn) (AssistantTurnTools, error)
	assistantCLIs     assistantCLIs

	policy          agentpolicy.Gate
	budget          budgets.Gate
	instanceStreams *instancelimits.Counter

	postLimiter *ratelimit.Limiter
	gate        *Gate

	heartbeatTicks func() (<-chan time.Time, func())
}

func (s *Service) SetGate(g *Gate) { s.gate = g }

func (s *Service) Gate() *Gate { return s.gate }

func New(sqlDB *sql.DB, agent Agent) *Service {
	closing, end := context.WithCancel(context.Background())
	return &Service{
		db: sqlDB, access: access.New(sqlDB, nil), agent: agent, closing: closing, endStreams: end, streams: map[int64]int{}, viewing: map[streamViewer]map[*viewerStream]struct{}{}, modelHolds: map[int64]*modelHold{}, guards: map[int64]*guard{}, histories: map[int64]history{}, unreadable: map[int64]int{}, originGuards: map[string]*originGuard{},
		readyWait: 5 * time.Second, longTurn: longTurn, modelWait: modelWait, admitLimit: admitLimit, admitMargin: admitMargin, putBackLimit: putBackLimit, exportTimeout: 30 * time.Second, linkWait: 10 * time.Second, heartbeat: 15 * time.Second, writeTimeout: time.Minute,
		maxStreams: 16, listWait: listLiveWait, sharedWait: sharedSearchWait, excerptWait: excerptWait, postLimiter: ratelimit.New(maxParticipantPosts, participantPostWindow, time.Now), gate: NewGate(),
		assistantCLIs: assistantCLIs{known: make(chan struct{})},
	}
}

func (s *Service) UseInstanceStreamLimit(c *instancelimits.Counter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.instanceStreams = c
}

func (s *Service) openStream(user int64) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[user] >= s.maxStreams {
		return nil, errUserStreams
	}
	slot, err := s.instanceStreams.Acquire()
	if err != nil {
		return nil, err
	}
	s.streams[user]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		slot()
		if s.streams[user]--; s.streams[user] <= 0 {
			delete(s.streams, user)
		}
	}, nil
}

var errUserStreams = errors.New("conversations: too many open event streams for this person")

type guard struct {
	held  chan struct{}
	users int
}

func (s *Service) lock(ctx context.Context, id int64) (func(), bool) {
	s.mu.Lock()
	g := s.guards[id]
	if g == nil {
		g = &guard{held: make(chan struct{}, 1)}
		s.guards[id] = g
	}
	g.users++
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if g.users--; g.users == 0 {
			delete(s.guards, id)
		}
	}
	select {
	case g.held <- struct{}{}:
	case <-ctx.Done():
		release()
		return nil, false
	}
	return func() {
		<-g.held
		release()
	}, true
}

func (s *Service) EndStreams() { s.cancel() }

func (s *Service) cancel() {
	s.spawnMu.Lock()
	defer s.spawnMu.Unlock()
	s.endStreams()
}

func (s *Service) Close(ctx context.Context) error {
	s.cancel()
	done := make(chan struct{})
	go func() {
		s.background.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) goBackground(run func()) {
	s.spawnMu.Lock()
	defer s.spawnMu.Unlock()
	if s.closing.Err() != nil {
		return
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		run()
	}()
}

const (
	RoleOwner       = "owner"
	RoleViewer      = "viewer"
	RoleParticipant = "participant"
)

type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Conversation struct {
	Agent          *ConversationAgent  `json:"agent,omitempty"`
	ID             int64               `json:"id"`
	WorkspaceID    int64               `json:"workspace_id"`
	Title          string              `json:"title"`
	Completed      bool                `json:"completed,omitempty"`
	CompletionSeq  int64               `json:"completion_version,omitempty"`
	ArchivedAt     *string             `json:"archived_at"`
	CreatedAt      string              `json:"created_at"`
	UpdatedAt      string              `json:"updated_at"`
	CLIPermissions string              `json:"cli_permissions"`
	Effort         *string             `json:"effort"`
	Origin         *ConversationOrigin `json:"origin"`
	Role           string              `json:"role"`
	Owner          Person              `json:"owner"`

	HeldPartsPending bool     `json:"held_parts_pending,omitempty"`
	OwnerOnly        bool     `json:"owner_only,omitempty"`
	StartNotes       []string `json:"start_notes,omitempty"`
	AccountTools     string   `json:"account_tools,omitempty"`

	agentID int64
	viewer  int64
}

type ConversationOrigin struct {
	Kind      string `json:"kind"`
	SpaceID   int64  `json:"space_id,omitempty"`
	AppID     int64  `json:"app_id,omitempty"`
	RoutineID int64  `json:"routine_id,omitempty"`
}

func (s *Service) effortNow(ctx context.Context, id int64) (string, error) {
	var v sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT effort FROM conversations WHERE id = ?`, id).Scan(&v); err != nil {
		return "", err
	}
	return v.String, nil
}

var errNotFound = errors.New("conversation not found")

const reachColumns = `c.id, c.workspace_id, c.agent_id, c.title, c.archived_at, c.created_at, c.updated_at, c.cli_permissions, c.effort,
	CASE WHEN c.origin IS NULL THEN NULL ELSE json_object('kind', c.origin_kind, 'space_id', c.origin_space_id, 'app_id', c.origin_app_id, 'routine_id', c.origin_routine_id) END,
	CASE WHEN c.owner_id = ?1 THEN 'owner' ELSE m.role END, c.owner_id, o.name, c.owner_id = ?1 AND c.completed = 1, CASE WHEN c.owner_id = ?1 THEN c.completion_version ELSE 0 END,
	` + heldPartsPendingSQL + `, c.owner_id = ?1 AND c.owner_only_content = 1, CASE WHEN c.owner_id = ?1 THEN c.start_notes END, ` + ownerAgentBadge + `, ` + accountToolsShown

const columns = `id, workspace_id, agent_id, title, archived_at, created_at, updated_at, cli_permissions, effort,
	CASE WHEN origin IS NULL THEN NULL ELSE json_object('kind', origin_kind, 'space_id', origin_space_id, 'app_id', origin_app_id, 'routine_id', origin_routine_id) END`

const reachFrom = `FROM conversations c
	JOIN users o ON o.id = c.owner_id AND o.disabled_at IS NULL
	LEFT JOIN conversation_members m ON m.conversation_id = c.id AND m.user_id = ?1`

const reachWhere = `c.trashed_at IS NULL AND ` + memberWhere

const memberWhere = `c.workspace_id = ?2
	AND c.workspace_id NOT IN (SELECT id FROM suspended_workspaces)
	AND EXISTS (SELECT 1 FROM memberships om WHERE om.workspace_id = c.workspace_id AND om.user_id = c.owner_id)
	AND (c.owner_id = ?1 OR (m.user_id IS NOT NULL
		AND EXISTS (SELECT 1 FROM memberships um WHERE um.workspace_id = c.workspace_id AND um.user_id = ?1)
		AND EXISTS (SELECT 1 FROM users cu WHERE cu.id = ?1 AND cu.disabled_at IS NULL)))`

func decodeOrigin(raw sql.NullString, c *Conversation) error {
	if !raw.Valid {
		return nil
	}
	var value ConversationOrigin
	if err := json.Unmarshal([]byte(raw.String), &value); err != nil {
		return err
	}
	c.Origin = &value
	return nil
}

func scanReach(row interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	var origin, notes, badge sql.NullString
	err := row.Scan(&c.ID, &c.WorkspaceID, &c.agentID, &c.Title, &c.ArchivedAt, &c.CreatedAt, &c.UpdatedAt, &c.CLIPermissions, &c.Effort, &origin,
		&c.Role, &c.Owner.ID, &c.Owner.Name, &c.Completed, &c.CompletionSeq, &c.HeldPartsPending, &c.OwnerOnly, &notes, &badge, &c.AccountTools)
	if err == nil && notes.Valid {
		err = json.Unmarshal([]byte(notes.String), &c.StartNotes)
	}
	if err == nil && badge.Valid {
		err = json.Unmarshal([]byte(badge.String), &c.Agent)
	}
	if err == nil {
		err = decodeOrigin(origin, &c)
	}
	return c, err
}

func scan(row interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	var origin sql.NullString
	err := row.Scan(&c.ID, &c.WorkspaceID, &c.agentID, &c.Title, &c.ArchivedAt, &c.CreatedAt, &c.UpdatedAt, &c.CLIPermissions, &c.Effort, &origin)
	if err == nil {
		err = decodeOrigin(origin, &c)
	}
	return c, err
}

func (s *Service) reach(ctx context.Context, workspace, user, id int64) (Conversation, error) {
	return reachIn(ctx, s.db, workspace, user, id)
}

func reachIn(ctx context.Context, q access.Querier, workspace, user, id int64) (Conversation, error) {
	c, err := scanReach(q.QueryRowContext(ctx, `SELECT `+reachColumns+` `+reachFrom+`
		WHERE c.id = ?3 AND `+reachWhere, user, workspace, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, errNotFound
	}
	c.viewer = user
	return c, err
}

func (s *Service) stillSame(ctx context.Context, c Conversation) error {
	now, err := s.reach(ctx, c.WorkspaceID, c.viewer, c.ID)
	if err != nil {
		return err
	}
	if now.Owner.ID != c.Owner.ID || now.agentID != c.agentID {
		return errNotFound
	}
	return nil
}

const hasWords = `(c.has_messages = 1 OR c.title <> '' OR EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id))`

func (s *Service) list(ctx context.Context, workspace, user int64, archived, shared bool) ([]Conversation, error) {
	who := `c.owner_id = ?1`
	if shared {
		who = `c.owner_id <> ?1`
	} else if !archived {
		who += ` AND ` + hasWords
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+reachColumns+` `+reachFrom+`
		WHERE `+reachWhere+` AND `+who+` AND (c.archived_at IS NOT NULL) = ?3
		ORDER BY c.updated_at DESC, c.id DESC`, user, workspace, archived)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Conversation{}
	for rows.Next() {
		c, err := scanReach(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

const maxRecent = 100

func (s *Service) Recent(ctx context.Context, workspace, user int64, limit int) ([]Conversation, error) {
	return s.recent(ctx, workspace, user, limit, false, false)
}

func (s *Service) RecentForToken(ctx context.Context, workspace, user int64, limit int) ([]Conversation, error) {
	return s.recent(ctx, workspace, user, limit, false, true)
}

func (s *Service) RecentShared(ctx context.Context, workspace, user int64, limit int) ([]Conversation, error) {
	return s.recent(ctx, workspace, user, limit, true, true)
}

func (s *Service) recent(ctx context.Context, workspace, user int64, limit int, shared, forToken bool) ([]Conversation, error) {
	limit = min(limit, maxRecent)
	if limit < 1 {
		return []Conversation{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+reachColumns+` `+reachFrom+`
		WHERE `+reachWhere+` AND (c.owner_id <> ?1) = ?4 AND c.archived_at IS NULL AND `+hasWords+`
		AND (?5 = 0 OR c.account_content = 0)
		ORDER BY c.updated_at DESC, c.id DESC LIMIT ?3`, user, workspace, limit, shared, forToken)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Conversation{}
	for rows.Next() {
		c, err := scanReach(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) Counts(ctx context.Context, workspace, user int64, since time.Time) (open, archived int, byDay map[string]int, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(c.archived_at IS NULL), 0), coalesce(sum(c.archived_at IS NOT NULL), 0)
		`+reachFrom+` WHERE `+reachWhere+` AND c.owner_id = ?1`, user, workspace).Scan(&open, &archived); err != nil {
		return 0, 0, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT substr(c.created_at, 1, 10), count(*)
		`+reachFrom+` WHERE `+reachWhere+` AND c.owner_id = ?1 AND c.created_at >= ?3
		GROUP BY 1`, user, workspace, since.UTC().Format("2006-01-02"))
	if err != nil {
		return 0, 0, nil, err
	}
	defer rows.Close()
	byDay = map[string]int{}
	for rows.Next() {
		var day string
		var n int
		if err := rows.Scan(&day, &n); err != nil {
			return 0, 0, nil, err
		}
		byDay[day] = n
	}
	return open, archived, byDay, rows.Err()
}

func (s *Service) update(ctx context.Context, workspace, user, id int64, title *string, archived *bool, cliPermissions, effort *string) (Conversation, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var before string
		var mustAsk bool
		err := tx.QueryRowContext(ctx, `SELECT cli_permissions, account_tools = 'on' OR account_content = 1 FROM conversations WHERE trashed_at IS NULL AND id = ? AND workspace_id = ? AND owner_id = ?`,
			id, workspace, user).Scan(&before, &mustAsk)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if mustAsk && cliPermissions != nil && *cliPermissions == agentpolicy.PermissionsAllowAll {
			return errAccountToolsAsk
		}
		if cliPermissions != nil && *cliPermissions == "allow_all" {
			if err := refuseRoutineAllowAll(ctx, tx, id); err != nil {
				return err
			}
		}
		err = tx.QueryRowContext(ctx, `UPDATE conversations SET
			title = coalesce(?1, title),
			archived_at = CASE WHEN ?2 IS NULL THEN archived_at WHEN ?2 THEN coalesce(archived_at, strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) END,
			cli_permissions = coalesce(?6, cli_permissions),
			effort = CASE WHEN ?7 IS NULL THEN effort WHEN ?7 = 'default' THEN NULL ELSE ?7 END,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
			WHERE trashed_at IS NULL AND id = ?3 AND workspace_id = ?4 AND owner_id = ?5
			AND EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = ?4 AND m.user_id = ?5)
			AND EXISTS (SELECT 1 FROM users u WHERE u.id = ?5 AND u.disabled_at IS NULL)
			RETURNING id`, title, archived, id, workspace, user, cliPermissions, effort).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if cliPermissions == nil || *cliPermissions == before {
			return nil
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Action: audit.ConversationPermissionsChanged,
			TargetType: audit.TargetUser, Target: user, Conversation: id, Details: audit.Details{"permissions": *cliPermissions}})
	})
	if err != nil {
		return Conversation{}, err
	}
	if archived != nil && *archived && s.onArchive != nil {
		s.onArchive(id)
	}
	return s.reach(ctx, workspace, user, id)
}

func (s *Service) OnArchive(h func(conversation int64)) { s.onArchive = h }

func (s *Service) touch(ctx context.Context, id, agentID int64, newMessage bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversations SET updated_at = CASE WHEN ?1 OR completed = 0 THEN strftime('%Y-%m-%dT%H:%M:%fZ', 'now') ELSE updated_at END,
		has_messages = 1, completed = CASE WHEN ?1 THEN 0 ELSE completed END WHERE id = ?2 AND agent_id = ?3 AND trashed_at IS NULL`, newMessage, id, agentID)
	return err
}

func (s *Service) markHasMessages(ctx context.Context, id, agentID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversations SET has_messages = 1 WHERE id = ? AND agent_id = ? AND has_messages = 0`, id, agentID)
	return err
}

const (
	modelWait   = 3 * time.Second
	admitLimit  = 20 * time.Second
	admitMargin = 2 * time.Second

	putBackLimit = 5 * time.Second
)

func (s *Service) settleAdmission(err error, admitBy time.Time) {
	if !definitelyRefused(err) {
		s.waitOutAdmission(admitBy)
	}
}

type modelHold struct {
	turn  chan struct{}
	users int
}

func (s *Service) holdModel(ctx context.Context, conversation int64) (func(), error) {
	s.mu.Lock()
	h := s.modelHolds[conversation]
	if h == nil {
		h = &modelHold{turn: make(chan struct{}, 1)}
		s.modelHolds[conversation] = h
	}
	h.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		h.users--
		if h.users == 0 {
			delete(s.modelHolds, conversation)
		}
		s.mu.Unlock()
	}
	select {
	case h.turn <- struct{}{}:
		return func() {
			<-h.turn
			leave()
		}, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
