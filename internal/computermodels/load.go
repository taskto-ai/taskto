package computermodels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	loadAgainAfter   = 10 * time.Minute
	loadsPerComputer = 4
	loadsWindow      = time.Minute
	loadLimit        = 10 * time.Minute
	firstMessageWait = 15 * time.Second
)

var (
	errLeft    = errors.New("another model was chosen")
	errStopped = errors.New("the server is stopping")

	beforeTheProgram = []Failure{Offline, Paused, Unsafe, Off, Busy}
)

type loading struct {
	use    use
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   chan struct{}
	once   ratelimit.Reservation
	chats  map[int64]bool
}

func (s *Service) ModelChosen(ctx context.Context, conversation, user int64, provider, model string) {
	s.leave(conversation, provider, model)
	owner, node, ok := providers.ParseComputer(provider)
	if !ok || owner != user || s.o.Computers == nil {
		return
	}
	u := use{provider: provider, node: node, model: model}
	unread, err := s.mayLoad(ctx, &u, conversation, user)
	if err != nil && !errors.Is(err, errAccess) && ctx.Err() == nil {
		slog.ErrorContext(ctx, "computer models: a chosen model could not be checked", "err", err)
	}
	if err == nil && unread {
		s.begin(u)
	}
}

func (s *Service) mayLoad(ctx context.Context, u *use, conversation, user int64) (unread bool, err error) {
	u.by, err = conversations.PrincipalOf(ctx, s.o.DB, conversation)
	if errors.Is(err, conversations.ErrInactive) || errors.Is(err, conversations.ErrShared) || err == nil && u.by.User != user {
		return false, errAccess
	}
	if err != nil {
		return false, err
	}
	if u.turnedOn, err = s.allowed(ctx, *u, agentpolicy.CheckModel); err != nil {
		return false, err
	}
	return s.o.Computers.ModelUnread(ctx, user, u.node, u.model)
}

func (s *Service) leave(conversation int64, provider, model string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.loads {
		if !l.chats[conversation] || l.use.provider == provider && l.use.model == model {
			continue
		}
		if delete(l.chats, conversation); len(l.chats) == 0 {
			l.cancel(errLeft)
		}
	}
}

func (s *Service) begin(u use) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.loads[u.node]
	if now != nil && now.use.model == u.model && now.use.turnedOn == u.turnedOn && now.ctx.Err() == nil {
		now.chats[u.by.Conversation] = true
		return
	}
	if s.stopped || s.calls[u.node] >= callsPerComputer {
		return
	}
	once, ok, _ := s.loaded.Reserve(fmt.Sprintf("%d/%s", u.turnedOn, u.model))
	if !ok {
		return
	}
	if ok, _ := s.loadsOf.Take(strconv.FormatInt(u.node, 10)); !ok {
		once.Give()
		return
	}
	if now != nil {
		now.cancel(errLeft)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	l := &loading{use: u, ctx: ctx, cancel: cancel, done: make(chan struct{}), once: once, chats: map[int64]bool{u.by.Conversation: true}}
	s.loads[u.node] = l
	s.calls[u.node]++
	s.running.Go(func() { s.load(l) })
}

func (s *Service) load(l *loading) {
	defer s.release(l.use.node)
	defer close(l.done)
	defer s.ended(l)
	defer l.cancel(nil)
	s.running.Go(func() { s.watch(l.ctx, l.use, l.cancel) })
	ctx, stop := context.WithTimeout(l.ctx, loadLimit)
	defer stop()
	err := s.o.Computers.LoadModel(ctx, l.use.by.User, l.use.node, l.use.model)
	if err == nil {
		return
	}
	code := codeOf(err)
	if errors.Is(context.Cause(l.ctx), errLeft) || slices.Contains(beforeTheProgram, code) {
		l.once.Give()
	}
	if l.ctx.Err() == nil {
		slog.Info("computer models: a chosen model was not loaded, and stays chosen", "code", string(code))
	}
}

func (s *Service) ended(l *loading) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loads[l.use.node] == l {
		delete(s.loads, l.use.node)
	}
}

func (s *Service) loadingFor(conversation int64) *loading {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.loads {
		if l.chats[conversation] {
			return l
		}
	}
	return nil
}

func (s *Service) AwaitModel(ctx context.Context, conversation int64) {
	l := s.loadingFor(conversation)
	if l == nil {
		return
	}
	wait := time.NewTimer(s.o.FirstWait)
	defer wait.Stop()
	select {
	case <-l.done:
	case <-wait.C:
	case <-ctx.Done():
	}
}

func (s *Service) Close() {
	s.mu.Lock()
	s.stopped = true
	for _, l := range s.loads {
		l.cancel(errStopped)
	}
	s.mu.Unlock()
	s.running.Wait()
}
