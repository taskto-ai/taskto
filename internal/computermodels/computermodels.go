package computermodels

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	Path           = "/model/chat"
	ProviderHeader = agenttools.ModelProviderHeader

	callsPerComputer = 6
	recheckEvery     = 2 * time.Second
)

type Computers interface {
	ModelAccess(ctx context.Context, user, workspace, node int64) (int64, error)
	ModelChat(ctx context.Context, user, node int64, chat nodemodels.Chat, event func([]byte) error) error
	ModelUnread(ctx context.Context, user, node int64, model string) (bool, error)
	LoadModel(ctx context.Context, user, node int64, model string) error
}

type Options struct {
	DB        *sql.DB
	Authorize func(*http.Request) (conversations.Principal, error)
	Policy    agentpolicy.Admitter
	Computers Computers
	Recheck   time.Duration
	FirstWait time.Duration
}

type Service struct {
	o       Options
	loaded  *ratelimit.Limiter
	loadsOf *ratelimit.Limiter
	running sync.WaitGroup

	mu      sync.Mutex
	calls   map[int64]int
	loads   map[int64]*loading
	stopped bool
}

func New(o Options) *Service {
	if o.Recheck <= 0 {
		o.Recheck = recheckEvery
	}
	if o.FirstWait <= 0 {
		o.FirstWait = firstMessageWait
	}
	return &Service{
		o: o, calls: map[int64]int{}, loads: map[int64]*loading{},
		loaded:  ratelimit.New(1, loadAgainAfter, time.Now),
		loadsOf: ratelimit.New(loadsPerComputer, loadsWindow, time.Now),
	}
}

var errAccess = errors.New("this conversation can't use that computer's model")

type use struct {
	by       conversations.Principal
	provider string
	node     int64
	model    string
	turnedOn int64
}

func (s *Service) take(node int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls[node] >= callsPerComputer {
		return false
	}
	s.calls[node]++
	return true
}

func (s *Service) release(node int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls[node]--; s.calls[node] == 0 {
		delete(s.calls, node)
	}
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != Path || r.URL.RawQuery != "" {
		refuse(w, http.StatusNotFound, Refused)
		return
	}
	provider := r.Header.Get(ProviderHeader)
	user, node, ok := providers.ParseComputer(provider)
	if !ok || s.o.Computers == nil {
		refuse(w, http.StatusConflict, Refused)
		return
	}
	by, err := s.o.Authorize(r)
	if err != nil || by.User != user {
		refuse(w, http.StatusConflict, Refused)
		return
	}
	chat, err := nodemodels.ParseChat(r.Body)
	if err != nil {
		refuse(w, http.StatusConflict, codeOf(err))
		return
	}
	u := use{by: by, provider: provider, node: node, model: chat.Model()}
	if u.turnedOn, err = s.allowed(r.Context(), u, agentpolicy.AdmitModel); err != nil {
		s.refused(r.Context(), w, err)
		return
	}
	if !s.take(node) {
		refuse(w, http.StatusConflict, Busy)
		return
	}
	defer s.release(node)
	s.relay(w, r, u, chat)
}

type admit func(ctx context.Context, a agentpolicy.Admitter, user, workspace int64, source agentpolicy.Source, provider, model string) error

func (s *Service) allowed(ctx context.Context, u use, admit admit) (int64, error) {
	now, err := conversations.PrincipalOf(ctx, s.o.DB, u.by.Conversation)
	if errors.Is(err, conversations.ErrInactive) {
		return 0, errAccess
	}
	if err != nil {
		return 0, err
	}
	if now != u.by {
		return 0, errAccess
	}
	mine, err := conversations.StartedByOwner(ctx, s.o.DB, u.by.Conversation)
	if err != nil {
		return 0, err
	}
	if !mine {
		return 0, errAccess
	}
	id, err := s.o.Computers.ModelAccess(ctx, u.by.User, u.by.Workspace, u.node)
	if errors.Is(err, nodes.ErrModelRefused) {
		return 0, errAccess
	}
	if err != nil {
		return 0, err
	}
	err = admit(ctx, s.o.Policy, u.by.User, u.by.Workspace, agentpolicy.SourcePersonalProvider, u.provider, u.model)
	if _, denied := agentpolicy.AsDenied(err); denied {
		return 0, errAccess
	}
	return id, err
}

func (s *Service) refused(ctx context.Context, w http.ResponseWriter, err error) {
	if errors.Is(err, errAccess) {
		refuse(w, http.StatusConflict, Refused)
		return
	}
	if ctx.Err() == nil {
		slog.ErrorContext(ctx, "computer models: a call could not be checked", "err", err)
	}
	refuse(w, http.StatusConflict, Failed)
}

func (s *Service) watch(ctx context.Context, u use, end context.CancelCauseFunc) {
	tick := time.NewTicker(s.o.Recheck)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		id, err := s.allowed(ctx, u, agentpolicy.CheckModel)
		if err == nil && id != u.turnedOn {
			err = errAccess
		}
		if err != nil {
			end(err)
			return
		}
	}
}

func (s *Service) relay(w http.ResponseWriter, r *http.Request, u use, chat nodemodels.Chat) {
	ctx, end := context.WithCancelCause(r.Context())
	var watching sync.WaitGroup
	defer watching.Wait()
	defer end(nil)
	watching.Go(func() { s.watch(ctx, u, end) })

	out := http.NewResponseController(w)
	started := false
	write := func(data []byte) error {
		if !started {
			started = true
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
		}
		if _, err := w.Write(append(append([]byte("data: "), data...), '\n', '\n')); err != nil {
			return err
		}
		return out.Flush()
	}
	err := s.o.Computers.ModelChat(ctx, u.by.User, u.node, chat, write)
	if err == nil {
		_ = write([]byte("[DONE]"))
		return
	}
	if r.Context().Err() != nil {
		panic(http.ErrAbortHandler)
	}
	code := codeOf(err)
	if cause := context.Cause(ctx); cause != nil {
		code = Failed
		if errors.Is(cause, errAccess) {
			code = Refused
		}
	}
	if !started {
		refuse(w, http.StatusConflict, code)
		return
	}
	body, err := json.Marshal(refusal{Error: failure{Code: code, Message: code.message()}})
	if err == nil {
		_ = write(body)
	}
}
