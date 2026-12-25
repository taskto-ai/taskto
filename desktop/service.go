package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

type serviceState string

const (
	serviceNone      serviceState = "none"
	serviceUser      serviceState = "user"
	serviceProtected serviceState = "protected"

	serviceMoveWait = 2 * time.Minute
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

type installedService struct {
	State   serviceState        `json:"state"`
	Active  bool                `json:"active"`
	Running []nodeactivity.Item `json:"running"`
}

func (p *Panel) installed() (installedService, error) {
	out, err := p.run("", "service", "status", "--json")
	if err != nil {
		return installedService{}, err
	}
	var found installedService
	if json.Unmarshal([]byte(out), &found) != nil {
		return installedService{}, errServiceUnknown
	}
	switch found.State {
	case serviceNone, serviceUser, serviceProtected:
		return found, nil
	}
	return installedService{}, errServiceUnknown
}

func (p *Panel) Service() (Service, error) {
	found, err := p.installed()
	return Service{State: found.State, Active: found.State == serviceUser && found.Active}, err
}

func (p *Panel) startAlone() error {
	found, err := p.installed()
	if err != nil {
		return err
	}
	switch found.State {
	case serviceUser:
		if !found.Active {
			return errServiceStopped
		}
		return errServiceUser
	case serviceProtected:
		return errServiceProtected
	}
	return p.client.start()
}

func (p *Panel) Start() error {
	p.starting.Lock()
	defer p.starting.Unlock()
	return p.noteStart(p.startAlone())
}

func (p *Panel) noteStart(err error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startProblem = ""
	if err != nil {
		p.startProblem = err.Error()
	}
	return err
}

func (p *Panel) MoveFromService() error {
	p.starting.Lock()
	defer p.starting.Unlock()
	found, err := p.installed()
	if err != nil {
		return err
	}
	if found.State == serviceProtected {
		return errServiceProtected
	}
	if found.State == serviceUser {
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
		return nil
	}
	if found, err := p.installed(); err == nil && len(found.Running) > 0 {
		return errWorkRunning
	}
	return failure
}
