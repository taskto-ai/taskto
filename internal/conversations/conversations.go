package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

type Runtime interface {
	CreateConversationOn(ctx context.Context, model agentrt.ModelRef) (int64, error)
	Submit(ctx context.Context, conversation int64, in agentrt.Input) (int64, error)
	Continue(ctx context.Context, conversation, revision int64, model agentrt.ModelRef, afterEntry int64) (int64, agentrt.ModelRef, error)
	Note(ctx context.Context, conversation int64, n agentrt.NoteInput) (int64, error)
	Wait(ctx context.Context, submission int64) (agentrt.Settled, error)
	Messages(ctx context.Context, conversation int64) ([]agentrt.Message, error)
	Model(ctx context.Context, conversation int64) (agentrt.ModelState, error)
	SetModel(ctx context.Context, conversation, revision int64, model agentrt.ModelRef) (int64, error)
	Abort(ctx context.Context, conversation int64) error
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
	agent        Agent
	capability   func(conversation, agentConversation int64) string
	questions    CLIQuestions
	models       Models
	language     func(r *http.Request, browser string) string
	userLanguage func(ctx context.Context, user int64) string
	watchSession func(r *http.Request, every time.Duration) (context.Context, context.CancelFunc)

	closing    context.Context
	endStreams context.CancelFunc

	mu         sync.Mutex
	streams    map[int64]int
	modelHolds map[int64]*modelHold
	guards     map[int64]*guard

	readyWait   time.Duration
	modelWait   time.Duration
	admitLimit  time.Duration
	admitMargin time.Duration

	reconcileEvery time.Duration
	reconcileFor   time.Duration
	putBackLimit   time.Duration
	exportTimeout  time.Duration
	heartbeat      time.Duration
	writeTimeout   time.Duration
	maxStreams     int

	heartbeatTicks func() (<-chan time.Time, func())
}

func New(sqlDB *sql.DB, agent Agent) *Service {
	closing, end := context.WithCancel(context.Background())
	return &Service{
		db: sqlDB, agent: agent, closing: closing, endStreams: end, streams: map[int64]int{}, modelHolds: map[int64]*modelHold{}, guards: map[int64]*guard{},
		readyWait: 5 * time.Second, modelWait: modelWait, admitLimit: admitLimit, admitMargin: admitMargin, reconcileEvery: reconcileEvery, reconcileFor: reconcileFor, putBackLimit: putBackLimit, exportTimeout: 30 * time.Second, heartbeat: 15 * time.Second, writeTimeout: time.Minute,
		maxStreams: 16,
	}
}

func (s *Service) openStream(user int64) (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[user] >= s.maxStreams {
		return nil, false
	}
	s.streams[user]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.streams[user]--; s.streams[user] <= 0 {
			delete(s.streams, user)
		}
	}, true
}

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

func (s *Service) EndStreams() { s.endStreams() }

type Conversation struct {
	ID             int64               `json:"id"`
	WorkspaceID    int64               `json:"workspace_id"`
	Title          string              `json:"title"`
	ArchivedAt     *string             `json:"archived_at"`
	CreatedAt      string              `json:"created_at"`
	UpdatedAt      string              `json:"updated_at"`
	CLIPermissions string              `json:"cli_permissions"`
	Origin         *ConversationOrigin `json:"origin"`

	agentID int64
}

type ConversationOrigin struct {
	Kind      string `json:"kind"`
	SpaceID   int64  `json:"space_id,omitempty"`
	AppID     int64  `json:"app_id,omitempty"`
	RoutineID int64  `json:"routine_id,omitempty"`
}

var errNotFound = errors.New("conversation not found")

const columns = `id, workspace_id, agent_id, title, archived_at, created_at, updated_at, cli_permissions,
	CASE WHEN origin IS NULL THEN NULL ELSE json_object('kind', origin_kind, 'space_id', origin_space_id, 'app_id', origin_app_id, 'routine_id', origin_routine_id) END`

func scan(row interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	var origin sql.NullString
	err := row.Scan(&c.ID, &c.WorkspaceID, &c.agentID, &c.Title, &c.ArchivedAt, &c.CreatedAt, &c.UpdatedAt, &c.CLIPermissions, &origin)
	if err == nil && origin.Valid {
		var value ConversationOrigin
		err = json.Unmarshal([]byte(origin.String), &value)
		if err == nil {
			c.Origin = &value
		}
	}
	return c, err
}

func (s *Service) find(ctx context.Context, workspace, user, id int64) (Conversation, error) {
	c, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM conversations c
		WHERE id = ? AND workspace_id = ? AND owner_id = ?
		AND EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id)
		AND EXISTS (SELECT 1 FROM users u WHERE u.id = c.owner_id AND u.disabled_at IS NULL)`,
		id, workspace, user))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, errNotFound
	}
	return c, err
}

func (s *Service) list(ctx context.Context, workspace, user int64, archived bool) ([]Conversation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM conversations
		WHERE workspace_id = ? AND owner_id = ? AND (archived_at IS NOT NULL) = ?
		ORDER BY updated_at DESC, id DESC`, workspace, user, archived)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Conversation{}
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) insert(ctx context.Context, workspace, user, agentID int64, title string) (Conversation, error) {
	return scan(s.db.QueryRowContext(ctx, `INSERT INTO conversations (workspace_id, owner_id, agent_id, title, usage_mark)
		VALUES (?, ?, ?, ?, 0) RETURNING `+columns, workspace, user, agentID, title))
}

func (s *Service) update(ctx context.Context, workspace, user, id int64, title *string, archived *bool, cliPermissions *string) (Conversation, error) {
	c, err := scan(s.db.QueryRowContext(ctx, `UPDATE conversations SET
		title = coalesce(?1, title),
		archived_at = CASE WHEN ?2 IS NULL THEN archived_at WHEN ?2 THEN coalesce(archived_at, strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) END,
		cli_permissions = coalesce(?6, cli_permissions),
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE id = ?3 AND workspace_id = ?4 AND owner_id = ?5
		AND EXISTS (SELECT 1 FROM memberships m WHERE m.workspace_id = ?4 AND m.user_id = ?5)
		AND EXISTS (SELECT 1 FROM users u WHERE u.id = ?5 AND u.disabled_at IS NULL)
		RETURNING `+columns, title, archived, id, workspace, user, cliPermissions))
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, errNotFound
	}
	return c, err
}

func (s *Service) touch(ctx context.Context, id, agentID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversations SET updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ? AND agent_id = ?`, id, agentID)
	return err
}

const (
	modelWait   = 3 * time.Second
	admitLimit  = 20 * time.Second
	admitMargin = 2 * time.Second

	reconcileEvery = 2 * time.Second
	reconcileFor   = 2 * time.Minute
	putBackLimit   = 5 * time.Second
)

func definitelyRefused(err error) bool {
	var refused *agentrt.StatusError
	var dial *net.OpError
	return errors.As(err, &refused) || (errors.As(err, &dial) && dial.Op == "dial")
}

func (s *Service) settleAdmission(err error, admitBy time.Time) {
	if definitelyRefused(err) {
		return
	}
	timer := time.NewTimer(time.Until(admitBy.Add(s.admitMargin)))
	defer timer.Stop()
	<-timer.C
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
