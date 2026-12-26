package main

import (
	"strconv"

	"taskto.ai/taskto/internal/nodeactivity"
)

type trayState string

const (
	trayConnected trayState = "connected"
	trayWorking   trayState = "working"
	trayPaused    trayState = "paused"
	trayOffline   trayState = "offline"
	trayAttention trayState = "attention"
)

const (
	reasonRefused  = "refused"
	reasonOffered  = "offered"
	reasonUnpaired = "unpaired"
)

var tunnelReasons = []string{reasonUnpaired, "no_workspaces", "revoked", "account_disabled", "record_unusable", "protocol"}

type trayFacts struct {
	paired  bool
	offered bool
	client  clientState
	tunnel  string
	doing   *nodeactivity.Report
}

func (f trayFacts) state() (trayState, string) {
	switch {
	case f.client == clientFailed:
		return trayAttention, reasonRefused
	case f.offered:
		return trayAttention, reasonOffered
	case !f.paired:
		return trayAttention, reasonUnpaired
	case f.client != clientRunning:
		return trayOffline, ""
	}
	for _, reason := range tunnelReasons {
		if f.tunnel == reason {
			return trayAttention, reason
		}
	}
	switch {
	case f.tunnel != "connected":
		return trayOffline, ""
	case f.doing != nil && f.doing.Paused:
		return trayPaused, ""
	case atWork(f.doing) > 0:
		return trayWorking, ""
	}
	return trayConnected, ""
}

func atWork(doing *nodeactivity.Report) int {
	if doing == nil {
		return 0
	}
	return len(doing.Running)
}

func jobsOf(doing *nodeactivity.Report) int {
	if doing == nil {
		return 0
	}
	jobs := 0
	for _, item := range doing.Running {
		if item.Kind == nodeactivity.Job {
			jobs++
		}
	}
	return jobs
}

func countText(running int) string {
	if running >= nodeactivity.MaxItems {
		return strconv.Itoa(nodeactivity.MaxItems) + "+"
	}
	return strconv.Itoa(running)
}
