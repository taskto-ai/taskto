package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/nodes"
)

var (
	handlerWait        = defaultHandlerWait
	conversationsWait  = defaultConversationsWait
	closeComputers     = closePairedComputers
	closeTerminals     = (*nodes.Service).CloseTerminals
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
	warmUpWait               = 5 * time.Second

	shutdownBudget = defaultShutdownGrace + defaultHandlerWait + emailWait + defaultConversationsWait + whiteboardWait +
		proxyGrace + defaultHandlerWait + schedulerWait + sidecarStopWait + warmUpWait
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

func closePairedComputers(svc *nodes.Service) error {
	if svc == nil {
		return nil
	}
	return svc.Close()
}

func startClosingComputers(svc *nodes.Service) <-chan error {
	done := make(chan error, 1)
	closer := closeComputers
	go func() { done <- closer(svc) }()
	return done
}

func waitForTerminals(svc *nodes.Service, limit time.Duration) {
	closed := make(chan struct{})
	closer := closeTerminals
	go func() {
		closer(svc)
		close(closed)
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-closed:
	case <-timer.C:
		slog.Warn("shutdown: terminals on paired computers did not end in time; their pages may not see why")
	}
}

func waitForComputers(done <-chan error, deadline time.Time) error {
	select {
	case err := <-done:
		return err
	default:
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return fmt.Errorf("%w: tunnels or requests of paired computers still run at the shutdown deadline", drain.ErrBusy)
	}
}

func stopServing(inflight *drain.Tracker, srv *http.Server, computers *nodes.Service, grace, wait time.Duration) (serverErr, computersErr error) {
	if computers == nil {
		return inflight.Shutdown(srv, grace, wait), nil
	}
	started := time.Now()
	deadline := started.Add(grace + wait)
	closed := startClosingComputers(computers)
	waitForTerminals(computers, grace/2)
	serverErr = inflight.Shutdown(srv, grace-time.Since(started), wait)
	computersErr = waitForComputers(closed, deadline)
	return serverErr, computersErr
}
