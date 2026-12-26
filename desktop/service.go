package main

import (
	"context"
	"errors"
	"time"

	"taskto.ai/taskto/internal/nodereport"
)

type serviceState string

const (
	serviceNone      serviceState = nodereport.ServiceNone
	serviceUser      serviceState = nodereport.ServiceUser
	serviceProtected serviceState = nodereport.ServiceProtected

	serviceMoveWait = 2 * time.Minute
	serviceEvery    = time.Minute
)

var (
	errServiceUser      = errors.New("service_user")
	errServiceStopped   = errors.New("service_stopped")
	errServiceProtected = errors.New("service_protected")
	errServiceUnknown   = errors.New("service_unknown")
	errWorkRunning      = errors.New("work_running")
)

type Service struct {
	State  serviceState `json:"state"`
	Active bool         `json:"active"`
}

func (s Service) refusal() error {
	switch s.State {
	case serviceUser:
		if !s.Active {
			return errServiceStopped
		}
		return errServiceUser
	case serviceProtected:
		return errServiceProtected
	}
	return nil
}

func (p *Panel) installed() (nodereport.Service, error) {
	reply, err := ask[nodereport.Service](p, "service", "status")
	if errors.Is(err, errReply) {
		return reply, errServiceUnknown
	}
	if err == nil {
		p.learn(Service{State: serviceState(reply.State), Active: reply.Active})
	}
	return reply, err
}

func (p *Panel) learn(found Service) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if found == p.service {
		return
	}
	if before := p.service.refusal(); before != nil && p.startProblem == before.Error() {
		p.startProblem = problemCode(found.refusal())
	}
	p.service = found
	p.client.tell()
}

func (p *Panel) Service() (Service, error) {
	found, err := p.installed()
	return Service{State: serviceState(found.State), Active: found.Active}, err
}

func (p *Panel) begin() error {
	if paired(p.stateDir) {
		return p.Start()
	}
	_, _ = p.Service()
	return nil
}

func (p *Panel) followService(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if state, _ := p.client.snapshot(); state != clientRunning && state != clientStopping {
			_, _ = p.Service()
		}
	}
}

func (p *Panel) startAlone() error {
	found, err := p.Service()
	if err != nil {
		return err
	}
	if err := found.refusal(); err != nil {
		return err
	}
	if p.client.start() != nil {
		return errClient
	}
	return nil
}

func (p *Panel) Start() error {
	p.starting.Lock()
	defer p.starting.Unlock()
	return p.noteStart(p.startAlone())
}

func problemCode(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (p *Panel) noteStart(err error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startProblem = problemCode(err)
	p.client.tell()
	return err
}

func (p *Panel) MoveFromService() error {
	p.starting.Lock()
	defer p.starting.Unlock()
	found, err := p.installed()
	if err != nil {
		return err
	}
	if found.State == nodereport.ServiceProtected {
		return errServiceProtected
	}
	if found.State == nodereport.ServiceUser {
		if err := p.removeService(); err != nil {
			return err
		}
	}
	if !paired(p.stateDir) {
		return p.noteStart(nil)
	}
	return p.noteStart(p.startAlone())
}

func (p *Panel) removeService() error {
	if doing := p.client.doing(); doing != nil && len(doing.Running) > 0 {
		return errWorkRunning
	}
	p.client.stop()
	ctx, cancel := context.WithTimeout(context.Background(), serviceMoveWait)
	defer cancel()
	_, failure := p.client.command(ctx, "", "service", "remove")
	if failure == nil {
		p.learn(Service{State: serviceNone})
		return nil
	}
	if found, err := p.installed(); err == nil && len(found.Running) > 0 {
		return errWorkRunning
	}
	return failure
}
