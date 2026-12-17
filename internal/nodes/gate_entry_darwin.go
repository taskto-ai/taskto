package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"time"
)

var (
	errGateNodeIdentity = errors.New("invalid node identity for the gate")
	nodeStartForm       = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{6}$`)
)

func nodeIdentityFromEnv(getenv func(string) string, pid int32) (nodeIdentity, error) {
	start := getenv(gateNodeStartEnv)
	version, err := strconv.ParseUint(getenv(gateNodeVersionEnv), 10, 32)
	if pid <= 0 || !nodeStartForm.MatchString(start) || err != nil || version == 0 {
		return nodeIdentity{}, errGateNodeIdentity
	}
	return nodeIdentity{PID: pid, Start: start, Version: uint32(version)}, nil
}

func (id nodeIdentity) env() []string {
	return []string{gateNodeStartEnv + "=" + id.Start, gateNodeVersionEnv + "=" + strconv.FormatUint(uint64(id.Version), 10)}
}

type gateEntryDeps struct {
	verify func() (*os.File, gateMetadata, error)
	getenv func(string) string
	listen func(gateMetadata) (*gateListener, error)
	accept func(context.Context, *gateListener, peerExpectation, peerProbe, time.Time) (*net.UnixConn, error)
	probe  peerProbe
	serve  func(net.Conn, gateMetadata) error
	now    func() time.Time
}

func GateEntry() error {
	return runGateEntry(gateEntryDeps{
		verify: verifiedGateSocket,
		getenv: os.Getenv,
		listen: func(m gateMetadata) (*gateListener, error) { return listenGateLink(gateLinkDir, m.GateUID) },
		accept: acceptNodePeer,
		probe:  systemPeerProbe,
		serve:  gateServe,
		now:    time.Now,
	})
}

func runGateEntry(d gateEntryDeps) error {
	deadline := d.now().Add(gateExchangeTimeout)
	socket, metadata, err := d.verify()
	if err != nil {
		return err
	}
	defer func() { _ = socket.Close() }()
	identity, err := nodeIdentityFromEnv(d.getenv, metadata.NodePID)
	if err != nil {
		return err
	}
	listener, err := d.listen(metadata)
	if err != nil {
		return err
	}
	conn, err := d.accept(context.Background(), listener, peerExpectation{UID: metadata.NodeUID, PID: identity.PID, Version: identity.Version, Start: identity.Start}, d.probe, deadline)
	if err != nil {
		return err
	}
	if err := gateLinkHandshake(conn, deadline); err != nil {
		_ = conn.Close()
		return err
	}
	return d.serve(newPeerConn(conn), metadata)
}

func gateLinkHandshake(conn *net.UnixConn, deadline time.Time) error {
	if err := receiveFrame("node", conn, nodeCompatibility, deadline); err != nil {
		return err
	}
	if err := sendFrame(conn, gateCompatibility, deadline); err != nil {
		return fmt.Errorf("send gate compatibility: %w", err)
	}
	if err := receiveFrame("node", conn, []byte{nodeAckByte}, deadline); err != nil {
		return err
	}
	return conn.SetDeadline(time.Time{})
}
