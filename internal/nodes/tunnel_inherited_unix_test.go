//go:build linux || darwin

package nodes

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"testing"
)

type inheritedSockets struct {
	t *testing.T
	http.ResponseWriter
	copies chan struct{}
}

func (s inheritedSockets) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := s.ResponseWriter.(http.Hijacker).Hijack()
	if err != nil {
		return nil, nil, err
	}
	inherited, err := conn.(*net.TCPConn).File()
	if err != nil {
		return nil, nil, err
	}
	s.t.Cleanup(func() { _ = inherited.Close() })
	s.copies <- struct{}{}
	return conn, rw, nil
}

func TestARemovedComputerIsToldWhileAnotherProgramHoldsACopyOfItsSocket(t *testing.T) {
	copies := make(chan struct{}, 8)
	e := newTunnelEnv(t, envOptions{wrap: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(inheritedSockets{t: t, ResponseWriter: w, copies: copies}, r)
		})
	}})
	id := e.node.NodeID
	g := startGate(t, always(e.gateRecord()), tunnelIdleLimit, productionTunnelEndpoint())
	g.serveNode()
	g.start()
	eventually(t, "the tunnel", func() bool { return e.s.Client(1, id) != nil })
	if len(copies) != 1 {
		t.Fatalf("%d copies of the tunnel's socket", len(copies))
	}
	if err := e.s.Revoke(t.Context(), 1, id); err != nil {
		t.Fatal(err)
	}
	g.awaitTold(t, func() bool { return len(g.report.all()) == 1 })
	if !strings.Contains(g.report.all()[0], "removed") {
		t.Fatalf("reports %q", g.report.all())
	}
}
