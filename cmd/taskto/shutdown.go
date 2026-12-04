package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/nodes"
)

var (
	handlerWait        = defaultHandlerWait
	conversationsWait  = defaultConversationsWait
	closeComputers     = func(svc *nodes.Service) error { return svc.Close() }
	closeConversations = func(ctx context.Context, convs *conversations.Service) error { return convs.Close(ctx) }
)

const (
	defaultShutdownGrace     = 10 * time.Second
	defaultHandlerWait       = 5 * time.Second
	emailWait                = 10 * time.Second
	defaultConversationsWait = 5 * time.Second
	whiteboardWait           = 10 * time.Second
	proxyGrace               = 5 * time.Second
	schedulerWait            = 10 * time.Second
	sidecarStopWait          = 20 * time.Second

	shutdownBudget = defaultShutdownGrace + defaultHandlerWait + emailWait + defaultConversationsWait + whiteboardWait +
		proxyGrace + defaultHandlerWait + schedulerWait + sidecarStopWait
)

type shutdownReport struct {
	errs []error
	busy bool
}

func (r *shutdownReport) note(what string, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, drain.ErrBusy) {
		r.busy = true
	}
	slog.Error("shutdown: "+what+" did not stop cleanly", "err", err)
	r.errs = append(r.errs, fmt.Errorf("%s: %w", what, err))
}

func (r *shutdownReport) err() error { return errors.Join(r.errs...) }

func startClosingComputers(svc *nodes.Service) <-chan error {
	done := make(chan error, 1)
	if svc == nil {
		done <- nil
		return done
	}
	go func() { done <- closeComputers(svc) }()
	return done
}

func waitForComputers(done <-chan error, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return fmt.Errorf("%w: tunnels or requests of paired computers still run after %s", drain.ErrBusy, wait)
	}
}
