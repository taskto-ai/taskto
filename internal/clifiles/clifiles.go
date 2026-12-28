package clifiles

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/schedule"
)

const (
	releaseSaveMargin = 5 * time.Minute
	keepUnsaved       = 7 * 24 * time.Hour
	defaultPurgeSave  = 15 * time.Second
	startTime         = 10 * time.Minute
)

const (
	ReasonShared   = "shared"
	ReasonDisabled = "disabled"
	ReasonComputer = "computer"
	ReasonFailed   = "failed"
	ReasonCollect  = "collect_failed"
	ReasonUnsaved  = "unsaved"
	CodeReadOnly   = "space_read_only"
	CodeOutside    = "outside_space"
	CodePrivate    = "agent_private"
	CodeSaveFailed = "save_failed"
	CodeNotSaved   = "not_saved"
	MyFiles        = "My files"
	maxChanges     = 200
	maxLeftOut     = 50
	listPage       = knowledge.MaxListLimit
	defaultMaxCopy = 3
	removalBudget  = 4 << 20
)

type Worker interface {
	FilesPut(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, remove []string, tarStream io.Reader) (cliworker.PutResult, error)
	FilesCollect(ctx context.Context, a cliowner.Account, conversation int64, lim cliworker.FileLimits, manifest []cliworker.FileState, out io.Writer) error
	FilesRemove(ctx context.Context, a cliowner.Account, conversation int64) (bool, error)
}

var (
	ErrNodeOffline = errors.New("the person's computer can't be reached now")
	ErrNodeGone    = errors.New("the computer isn't the person's any more")
	errNoWorker    = errors.New("there is no worker for the working folder")
)

type Nodes interface {
	Node(ctx context.Context, user, workspace, node int64) (Worker, cliowner.Account, error)
}

type Spaces interface {
	Readable(ctx context.Context, userID, workspaceID int64) ([]access.Space, error)
	Check(ctx context.Context, userID, spaceID int64) (access.Space, error)
	Disabled(ctx context.Context, userID int64) (bool, error)
}

type Knowledge interface {
	Head(ctx context.Context, sp access.Space) (string, error)
	ListAt(ctx context.Context, sp access.Space, at, prefix, after string, limit int) (knowledge.Page, error)
	Stream(ctx context.Context, sp access.Space, name, at string) (knowledge.Entry, io.ReadCloser, error)
	Apply(ctx context.Context, sp access.Space, ops []knowledge.Op, by knowledge.Author, message string) (knowledge.ApplyResult, error)
	MaxFileSize() int64
}

type Conversations interface {
	OthersCanRead(ctx context.Context, conversation int64) (bool, error)
}

type Options struct {
	DB            *sql.DB
	Spaces        Spaces
	Knowledge     Knowledge
	Conversations Conversations
	Worker        Worker
	Nodes         Nodes
	Policy        agentpolicy.Admitter
	Account       func(ctx context.Context, user int64) (cliowner.Account, error)
	Author        func(ctx context.Context, user int64) (knowledge.Author, error)
	Limits        cliworker.FileLimits
	MaxFolders    int
	RemovalBudget int
	Now           func() time.Time
	Idle          time.Duration
	PurgeSave     time.Duration
	Scheduler     *schedule.Service
	UploadPause   time.Duration
	UploadAbove   int64
}

type Turn struct {
	Conversation int64
	User         int64
	Workspace    int64
	Agent        string
	Node         int64
	onlyIdle     bool
}

type Service struct {
	o         Options
	mu        sync.Mutex
	wg        sync.WaitGroup
	locks     map[int64]*sync.Mutex
	noUploads map[int64]time.Time
	given     map[int64]bool
	untold    map[int64]cliworker.FilesSummary
}

func New(o Options) *Service {
	if o.Idle <= 0 {
		o.Idle = defaultIdle
	}
	if o.PurgeSave <= 0 {
		o.PurgeSave = defaultPurgeSave
	}
	if o.Author == nil {
		o.Author = authorOf(o.DB)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.MaxFolders <= 0 {
		o.MaxFolders = defaultMaxCopy
	}
	if o.RemovalBudget <= 0 {
		o.RemovalBudget = removalBudget
	}
	if o.Limits == (cliworker.FileLimits{}) {
		o.Limits = cliworker.DefaultFileLimits()
	}
	return &Service{o: o, locks: map[int64]*sync.Mutex{}}
}

func (s *Service) mutex(conversation int64) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.locks[conversation]
	if !ok {
		m = &sync.Mutex{}
		s.locks[conversation] = m
	}
	return m
}

func (s *Service) lock(conversation int64) func() {
	m := s.mutex(conversation)
	m.Lock()
	return m.Unlock
}

func (s *Service) forgetDeleted(conversation int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.untold, conversation)
	delete(s.given, conversation)
	delete(s.locks, conversation)
}

func (s *Service) limits() cliworker.FileLimits {
	lim := s.o.Limits
	if max := s.o.Knowledge.MaxFileSize(); max > 0 && lim.File > max {
		lim.File = max
	}
	return lim
}

func authorOf(db *sql.DB) func(ctx context.Context, user int64) (knowledge.Author, error) {
	return func(ctx context.Context, user int64) (knowledge.Author, error) {
		var a knowledge.Author
		err := db.QueryRowContext(ctx, `SELECT name, email FROM users WHERE id = ?`, user).Scan(&a.Name, &a.Email)
		return a, err
	}
}

func (s *Service) releaseTimeout() time.Duration {
	return time.Duration(s.limits().Seconds)*time.Second + releaseSaveMargin
}

func (s *Service) placeOf(ctx context.Context, user, workspace, node int64) (Worker, cliowner.Account, error) {
	if node != 0 {
		if s.o.Nodes == nil {
			return nil, cliowner.Account{}, ErrNodeGone
		}
		return s.o.Nodes.Node(ctx, user, workspace, node)
	}
	if s.o.Worker == nil {
		return nil, cliowner.Account{}, errNoWorker
	}
	acct, err := s.o.Account(ctx, user)
	return s.o.Worker, acct, err
}

func (s *Service) placeOfRows(ctx context.Context, t Turn, rows []*copyRow) (Worker, cliowner.Account, error) {
	worker, acct, err := s.placeOf(ctx, t.User, t.Workspace, rows[0].node)
	acct.CopyIdle = t.onlyIdle
	return worker, acct, err
}
