//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

var errGateStopped = errors.New("gate stopped")

type gateMetadata struct {
	supervisorMetadata
	NodePID int32
}

func gateServe(peer net.Conn, metadata gateMetadata) error {
	request, reply, err := claimGatePairPipes()
	if err != nil {
		_ = peer.Close()
		return err
	}
	return serveGate(peer, request, reply, gatePairHandler(metadata), productionGateTunnel(metadata))
}

func productionGateTunnel(metadata gateMetadata) gateTunnel {
	load := func() (gateRecord, recordState) { return loadGateRecord(metadata.GateUID, metadata.GateGID) }
	report := func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node gate: %s\n", message) }
	return gateTunnel{
		status: productionGateStatus(metadata.GateUID, metadata.GateGID, report),
		load:   load,
		dial:   productionTunnelEndpoint().dial,
		sleep:  realSuperviseClock().sleep,
		jitter: tunnelJitter,
		report: report,
		idle:   tunnelIdleLimit,
		now:    time.Now,
		relay:  productionGateRelay(load),
	}
}

func serveGate(peer net.Conn, request io.ReadCloser, reply io.WriteCloser, handle pairHandler, tunnel gateTunnel) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pairEnd, tunnelEnd := make(chan error, 1), make(chan error, 1)
	go func() { pairEnd <- servePairRequests(ctx, request, reply, handle) }()
	go func() { tunnelEnd <- tunnel.run(ctx, peer) }()
	var err error
	tunnelRunning := false
	select {
	case err = <-pairEnd:
		tunnelRunning = true
	case err = <-tunnelEnd:
	}
	cancel()
	_ = peer.Close()
	_ = request.Close()
	_ = reply.Close()
	if tunnelRunning {
		err = errors.Join(err, <-tunnelEnd)
	}
	return errors.Join(errGateStopped, err)
}
