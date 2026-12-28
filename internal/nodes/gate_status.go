package nodes

import (
	"sync"
	"time"

	"taskto.ai/taskto/internal/nodereport"
)

const (
	gateStatusRefresh = 5 * time.Minute
	gateStatusStale   = 15 * time.Minute
	gateStatusSkew    = 5 * time.Minute
)

type StatusState string

const (
	StatusCurrent    StatusState = "current"
	StatusStale      StatusState = "stale"
	StatusMissing    StatusState = "missing"
	StatusInvalid    StatusState = "invalid"
	StatusNeedsRoot  StatusState = "needs-root"
	StatusNotChecked StatusState = "not-checked"
)

type TunnelCode string

const (
	TunnelUnpaired       TunnelCode = "unpaired"
	TunnelRecordUnusable TunnelCode = "record_unusable"
	TunnelConnecting     TunnelCode = "connecting"
	TunnelConnected      TunnelCode = "connected"
	TunnelRetrying       TunnelCode = "retrying"
	TunnelRevoked        TunnelCode = "revoked"
	TunnelAccountOff     TunnelCode = "account_disabled"
	TunnelNoWorkspaces   TunnelCode = "no_workspaces"
	TunnelProtocol       TunnelCode = "protocol"
)

var tunnelCodes = []TunnelCode{
	TunnelUnpaired, TunnelRecordUnusable, TunnelConnecting, TunnelConnected, TunnelRetrying,
	TunnelRevoked, TunnelAccountOff, TunnelNoWorkspaces, TunnelProtocol,
}

type GateStatus struct {
	Server  string
	Tunnel  TunnelCode
	Written time.Time
	Node    int64
}

type gateStatusKeeper struct {
	write  func(GateStatus) error
	report func(string)
	now    func() time.Time
	every  time.Duration

	mu     sync.Mutex
	server string
	code   TunnelCode
	node   int64
}

func newGateStatusKeeper(write func(GateStatus) error, report func(string), now func() time.Time) *gateStatusKeeper {
	return &gateStatusKeeper{write: write, report: report, now: now, every: gateStatusRefresh}
}

func (k *gateStatusKeeper) note(server string, code TunnelCode) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.code == code && k.server == server {
		return
	}
	if k.server != server {
		k.node = 0
	}
	k.server, k.code = server, code
	k.publish()
}

func (k *gateStatusKeeper) connected(server string, node int64) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.server, k.code, k.node = server, TunnelConnected, node
	k.publish()
}

func (k *gateStatusKeeper) publish() {
	if err := k.write(GateStatus{Server: k.server, Tunnel: k.code, Written: k.now(), Node: k.node}); err != nil {
		k.report("the status file could not be written")
	}
}

func (k *gateStatusKeeper) keep(stop <-chan struct{}) {
	if k == nil {
		return
	}
	ticker := time.NewTicker(k.every)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			k.mu.Lock()
			if k.code != "" {
				k.publish()
			}
			k.mu.Unlock()
		}
	}
}

func tunnelReport(found GateStatus, state StatusState) nodereport.Status {
	if state != StatusCurrent && state != StatusStale {
		return nodereport.Status{State: string(state)}
	}
	return nodereport.Status{State: string(state), Tunnel: string(found.Tunnel), Written: found.Written.UTC().Format(time.RFC3339)}
}
