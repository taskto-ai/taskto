package conversations

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/instancelimits"
)

var interrupted = []byte(`{"type":"end","kind":"interrupted"}`)

type streamViewer struct{ workspace, conversation, agent, user int64 }

type viewerStream struct{ cancel context.CancelFunc }

func (s *Service) watchViewer(c Conversation, cancel context.CancelFunc) func() {
	key := streamViewer{c.WorkspaceID, c.ID, c.agentID, c.viewer}
	stream := &viewerStream{cancel: cancel}
	s.mu.Lock()
	if s.viewing[key] == nil {
		s.viewing[key] = map[*viewerStream]struct{}{}
	}
	s.viewing[key][stream] = struct{}{}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.viewing[key], stream)
		if len(s.viewing[key]) == 0 {
			delete(s.viewing, key)
		}
	}
}

func (s *Service) endViewerStreams(conversation, user int64) {
	s.mu.Lock()
	var ended []context.CancelFunc
	for key, streams := range s.viewing {
		if key.conversation != conversation || key.user != user {
			continue
		}
		for stream := range streams {
			ended = append(ended, stream.cancel)
		}
		delete(s.viewing, key)
	}
	s.mu.Unlock()
	for _, cancel := range ended {
		cancel()
	}
}

func (s *Service) EndWorkspaceStreams(workspace int64) {
	s.mu.Lock()
	var ended []context.CancelFunc
	for key, streams := range s.viewing {
		if key.workspace != workspace {
			continue
		}
		for stream := range streams {
			ended = append(ended, stream.cancel)
		}
		delete(s.viewing, key)
	}
	s.mu.Unlock()
	for _, cancel := range ended {
		cancel()
	}
}

func (s *Service) watchConversation(id int64, ctx context.Context, cancel context.CancelFunc) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watchers == nil {
		s.watchers = make(map[int64]map[context.Context]context.CancelFunc)
	}
	if s.watchers[id] == nil {
		s.watchers[id] = make(map[context.Context]context.CancelFunc)
	}
	s.watchers[id][ctx] = cancel
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watchers[id], ctx)
		if len(s.watchers[id]) == 0 {
			delete(s.watchers, id)
		}
	}
}

func (s *Service) interruptConversation(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cancel := range s.watchers[id] {
		cancel()
	}
}

func (s *Service) handleEvents(w http.ResponseWriter, r *http.Request) {
	c, ok := s.conversationInPath(w, r)
	if !ok {
		return
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	user, _ := caller(r)
	sessionCtx, stopWatch := s.watchSession(r, s.heartbeat)
	defer stopWatch()
	if sessionCtx.Err() != nil {
		apierr.Write(w, http.StatusUnauthorized, apierr.CodeNotLoggedIn, "log in first")
		return
	}
	closeStream, err := s.openStream(user)
	if full, ok := instancelimits.AsFull(err); ok {
		apierr.WriteError(w, full.API())
		return
	}
	if err != nil {
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeTooManyStreams,
			fmt.Sprintf("too many open event streams (at most %d per user): close one first", s.maxStreams), apierr.Params{"max": s.maxStreams})
		return
	}
	defer closeStream()
	ctx, cancel := context.WithCancel(sessionCtx)
	defer cancel()
	defer context.AfterFunc(s.closing, cancel)()
	defer s.watchConversation(c.ID, ctx, cancel)()
	if !s.stillReadable(w, r, c) {
		return
	}
	source, err := followRuntime(ctx, rt, c.agentID)
	if err != nil {
		conversationError(w, r, c, err)
		return
	}
	defer func() { source.stop() }()
	defer s.watchViewer(c, cancel)()
	if err := s.stillSame(ctx, c); err != nil {
		if errors.Is(err, errNotFound) {
			apierr.Write(w, http.StatusNotFound, apierr.CodeConversationNotFound, errNotFound.Error())
		} else {
			serverError(w, r, err)
		}
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	out := &eventWriter{w: w, rc: http.NewResponseController(w), timeout: s.writeTimeout}
	defer func() { _ = out.rc.SetWriteDeadline(time.Time{}) }()
	if out.write([]byte("retry: 2000\n\n")) != nil {
		return
	}

	heartbeat, stopHeartbeat := s.heartbeatClock()
	defer stopHeartbeat()
	const maxFailedChecks = 3
	failedChecks := 0
	filter := &viewerFilter{owner: c.Role == RoleOwner}
	if c.Role != RoleOwner {
		hold, err := readerHold(ctx, s.db, c.ID)
		if err != nil {
			slog.WarnContext(ctx, "conversations: reading a stream's hold", "conversation", c.ID, "err", err)
			_ = out.event(interrupted)
			return
		}
		filter = readerFilter(hold, s.sharedSpacesIn(ctx, c.WorkspaceID))
	}
	for {
		select {
		case ev := <-source.events:
			if ctx.Err() != nil || (c.Role != RoleOwner && s.stillSame(ctx, c) != nil) {
				if r.Context().Err() == nil {
					_ = out.event(interrupted)
				}
				return
			}
			data, err := filter.redact([]byte(ev.Raw))
			if errors.Is(err, errFreshSnapshot) {
				source.stop()
				fresh, err := followRuntime(ctx, rt, c.agentID)
				if err != nil {
					slog.WarnContext(ctx, "conversations: a reader's fresh snapshot", "conversation", c.ID, "err", err)
					_ = out.event(interrupted)
					return
				}
				source = fresh
				continue
			}
			if err != nil {
				slog.WarnContext(ctx, "conversations: an event couldn't be read", "conversation", c.ID, "err", err)
				_ = out.event(interrupted)
				return
			}
			if err := out.event(data); err != nil {
				if errors.Is(err, errBadLine) {
					slog.WarnContext(ctx, "conversations: the agent runtime sent a line with a line break", "conversation", c.ID)
					_ = out.event(interrupted)
				}
				return
			}
			if ev.Type == "end" {
				return
			}
		case err := <-source.failed:
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				slog.WarnContext(ctx, "conversations: event stream broke", "conversation", c.ID, "err", err)
			}
			if r.Context().Err() == nil {
				_ = out.event(interrupted)
			}
			return
		case <-heartbeat:
			switch err := s.stillSame(ctx, c); {
			case errors.Is(err, errNotFound):
				_ = out.event(interrupted)
				return
			case err != nil:
				if ctx.Err() != nil {
					if r.Context().Err() == nil {
						_ = out.event(interrupted)
					}
					return
				}
				failedChecks++
				slog.WarnContext(ctx, "conversations: checking a stream's access", "conversation", c.ID, "err", err, "failed_checks", failedChecks)
				if failedChecks >= maxFailedChecks {
					_ = out.event(interrupted)
					return
				}
			default:
				failedChecks = 0
			}
			if out.write([]byte(": heartbeat\n\n")) != nil {
				return
			}
		case <-ctx.Done():
			if r.Context().Err() == nil {
				_ = out.event(interrupted)
			}
			return
		}
	}
}

type runtimeEvents struct {
	events chan agentrt.Event
	failed chan error
	stop   func()
}

func followRuntime(ctx context.Context, rt Runtime, agentID int64) (*runtimeEvents, error) {
	ctx, cancel := context.WithCancel(ctx)
	watch, err := rt.Watch(ctx, agentID)
	if err != nil {
		cancel()
		return nil, err
	}
	source := &runtimeEvents{events: make(chan agentrt.Event), failed: make(chan error, 1), stop: func() {
		cancel()
		_ = watch.Close()
	}}
	go func() {
		for {
			ev, err := watch.Next()
			if err != nil {
				source.failed <- err
				return
			}
			select {
			case source.events <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return source, nil
}

func (s *Service) heartbeatClock() (<-chan time.Time, func()) {
	if s.heartbeatTicks != nil {
		return s.heartbeatTicks()
	}
	t := time.NewTicker(s.heartbeat)
	return t.C, t.Stop
}

type eventWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
}

var errBadLine = errors.New("conversations: line break in an event")

func (e *eventWriter) event(data []byte) error {
	if bytes.ContainsAny(data, "\r\n") {
		return errBadLine
	}
	buf := append([]byte("data: "), data...)
	return e.write(append(buf, '\n', '\n'))
}

func (e *eventWriter) write(p []byte) error {
	if err := e.rc.SetWriteDeadline(time.Now().Add(e.timeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if _, err := e.w.Write(p); err != nil {
		return err
	}
	return e.rc.Flush()
}
