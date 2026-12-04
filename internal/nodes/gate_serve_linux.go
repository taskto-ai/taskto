package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
)

var errGateStopped = errors.New("gate stopped")

func gateServe(peer net.Conn, metadata gateMetadata) error {
	request, reply, err := claimGatePairPipes()
	if err != nil {
		_ = peer.Close()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ends := make(chan error, 2)
	go func() {
		ends <- servePairRequests(ctx, request, reply, gatePairHandler(metadata))
	}()
	tunnel := gateTunnel{
		load:   func() (gateRecord, recordState) { return loadGateRecord(metadata.GateUID, metadata.GateGID) },
		dial:   productionTunnelEndpoint().dial,
		sleep:  realSuperviseClock().sleep,
		jitter: tunnelJitter,
		report: func(message string) { _, _ = fmt.Fprintf(os.Stderr, "taskto node gate: %s\n", message) },
		idle:   tunnelIdleLimit,
	}
	go func() { ends <- tunnel.run(ctx, peer) }()
	err = <-ends
	cancel()
	_ = peer.Close()
	_ = request.Close()
	_ = reply.Close()
	return errors.Join(errGateStopped, err)
}
