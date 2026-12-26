package main

import (
	"slices"
	"time"
)

const (
	reasonService        = "service_runs"
	reasonServiceOffline = "service_offline"
	reasonServiceStopped = "service_stopped"
	reasonProtected      = "service_protected"
	reasonUnstarted      = "unstarted"
)

type serviceFacts struct {
	service   Service
	tunnel    string
	unstarted bool
}

func (p *Panel) beside() serviceFacts {
	tunnel := readTunnel(p.stateDir, time.Now()).Tunnel
	p.mu.Lock()
	defer p.mu.Unlock()
	return serviceFacts{service: p.service, tunnel: tunnel, unstarted: p.startProblem != ""}
}

func (s serviceFacts) state(f trayFacts) (trayState, string, bool) {
	switch {
	case f.client == clientRunning, f.client == clientStopping, f.offered:
		return "", "", false
	case s.service.State == serviceProtected:
		return trayOffline, reasonProtected, true
	case !f.paired:
		return "", "", false
	case s.service.State == serviceUser:
		return s.serviceState()
	case s.unstarted && f.client != clientFailed:
		return trayAttention, reasonUnstarted, true
	}
	return "", "", false
}

func (s serviceFacts) serviceState() (trayState, string, bool) {
	switch {
	case !s.service.Active:
		return trayAttention, reasonServiceStopped, true
	case slices.Contains(tunnelReasons, s.tunnel):
		return trayAttention, s.tunnel, true
	case s.tunnel == "connected":
		return trayConnected, reasonService, true
	}
	return trayOffline, reasonServiceOffline, true
}

func (w words) lookBeside(f trayFacts, s serviceFacts, shown bool) trayLook {
	look := w.look(f, shown)
	state, reason, found := s.state(f)
	if !found {
		return look
	}
	look.state, look.line = state, w.say(string(state))+": "+w.say(reason)
	if reason == reasonProtected {
		look.line = w.say(reason)
	}
	look.tooltip = "taskto · " + look.line
	return look
}
