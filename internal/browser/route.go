package browser

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"

	"taskto.ai/taskto/internal/cliowner"
)

const RouteSecretSize = 32

var (
	ErrRouteUnavailable = errors.New("routing the browser through a paired computer isn't available here")
	ErrRouteChanged     = errors.New("the browser runs with another route: start it again")
	errRoutedStart      = errors.New("the browser could not start with its route")
)

type StartOption func(*startOptions)

type startOptions struct {
	secret []byte
	bad    bool
}

func WithRoute(secret []byte) StartOption {
	return func(o *startOptions) {
		if len(secret) != RouteSecretSize {
			o.bad = true
			return
		}
		o.secret = append([]byte(nil), secret...)
	}
}

type routeWant struct {
	secret []byte
	fp     [sha256.Size]byte
}

func routeOf(opts []StartOption) (*routeWant, error) {
	var o startOptions
	for _, opt := range opts {
		opt(&o)
	}
	if o.bad {
		return nil, badf("the route's secret must be %d bytes", RouteSecretSize)
	}
	if o.secret == nil {
		return nil, nil
	}
	return &routeWant{secret: o.secret, fp: sha256.Sum256(o.secret)}, nil
}

func (s *session) routeExit() chan struct{} {
	if s.route == nil {
		return nil
	}
	return s.waits[0]
}

func sameRoute(a, b *routeWant) bool {
	if a == nil || b == nil {
		return a == b
	}
	return subtle.ConstantTimeCompare(a.fp[:], b.fp[:]) == 1
}

type routeHost interface {
	RouteUID(a cliowner.Account) (int, error)
}

func (m *Manager) RouteAvailable() bool {
	_, ok := m.cfg.Host.(routeHost)
	return ok
}

func routeFlags(port int) []string {
	return []string{
		"--proxy-server=http://127.0.0.1:" + strconv.Itoa(port),
		"--proxy-bypass-list=<-loopback>",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
	}
}

type routeLink struct {
	port   int
	groupW *os.File
	ackR   *os.File
}

func (l *routeLink) close() {
	l.groupW.Close()
	l.ackR.Close()
}

func (l *routeLink) handOff(ctx context.Context, group int, exited <-chan struct{}) error {
	if _, err := fmt.Fprintf(l.groupW, "%d\n", group); err != nil {
		return errors.New("the route didn't take the browser's process group")
	}
	got := make(chan bool, 1)
	go func() {
		b := make([]byte, 3)
		_, err := io.ReadFull(l.ackR, b)
		got <- err == nil && string(b) == "ok\n"
	}()
	select {
	case ok := <-got:
		if !ok {
			return errors.New("the route didn't confirm")
		}
		return nil
	case <-exited:
		return errors.New("the route exited")
	case <-ctx.Done():
		l.ackR.Close()
		return errors.New("the route didn't confirm in time")
	}
}

func (m *Manager) startRoute(s *session) (*routeLink, error) {
	ln, err := new(net.ListenConfig).Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	held, err := ln.(*net.TCPListener).File()
	ln.Close()
	if err != nil {
		return nil, err
	}
	s.closers = append(s.closers, held)
	groupR, groupW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	ackR, ackW, err := os.Pipe()
	if err != nil {
		groupR.Close()
		groupW.Close()
		return nil, err
	}
	var secret [RouteSecretSize]byte
	copy(secret[:], s.route.secret)
	err = m.add(s, m.cfg.Host, s.acct, ProcSpec{Program: Route, Kind: Personal, Route: &secret}, held, groupR, ackW)
	groupR.Close()
	ackW.Close()
	clear(s.route.secret)
	s.route.secret = nil
	if err != nil {
		groupW.Close()
		ackR.Close()
		return nil, err
	}
	return &routeLink{port: port, groupW: groupW, ackR: ackR}, nil
}
