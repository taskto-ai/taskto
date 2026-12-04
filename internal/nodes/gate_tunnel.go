package nodes

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/egress"
)

const (
	tunnelIdleLimit            = 90 * time.Second
	tunnelUpgradeTimeout       = 15 * time.Second
	tunnelPollInterval         = 2 * time.Second
	tunnelBackoffMin           = time.Second
	tunnelBackoffMax           = time.Minute
	tunnelReplyLimit           = 512
	tunnelUpgradeResponseLimit = 16 << 10
	tunnelTicketLength         = 22
)

var (
	errTunnelProtocol    = errors.New("the server does not speak this protocol version")
	errTunnelRefused     = errors.New("the server refused the connection")
	errTunnelReply       = errors.New("invalid server reply")
	errTunnelEnded       = errors.New("the tunnel ended")
	errTunnelCertificate = errors.New("the server's certificate was refused")
)

type tunnelEndpoint struct {
	secure, loopback         *http.Client
	secureDialer, loopDialer *egress.Dialer
	tlsConfig                *tls.Config
	upgradeTimeout           time.Duration
}

func productionTunnelEndpoint() tunnelEndpoint {
	return tunnelEndpoint{
		secure:       pairHTTPSClient,
		loopback:     pairLoopbackClient,
		secureDialer: &egress.Dialer{Policy: pairHTTPSPolicy},
		loopDialer:   &egress.Dialer{Policy: pairLoopbackPolicy},
	}
}

func (e tunnelEndpoint) dial(ctx context.Context, record gateRecord) (net.Conn, error) {
	target, err := url.Parse(record.server)
	if err != nil || validPairServer(record.server) != nil {
		return nil, errGateRecord
	}
	client, dialer := e.secure, e.secureDialer
	if target.Scheme == "http" {
		client, dialer = e.loopback, e.loopDialer
	}
	ticket, err := registerTunnel(ctx, client, record)
	if err != nil {
		return nil, err
	}
	return e.upgrade(ctx, dialer, target, record.credential, ticket)
}

func registerTunnel(ctx context.Context, client *http.Client, record gateRecord) (string, error) {
	body, err := json.Marshal(map[string]any{"protocol": pairProtocol, "version": GateVersion})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(record.server, "/")+"/node/connect", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+record.credential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("the server could not be reached")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUpgradeRequired {
		return "", errTunnelProtocol
	}
	if resp.StatusCode != http.StatusCreated {
		return "", errTunnelRefused
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, tunnelReplyLimit+1))
	if err != nil || len(data) > tunnelReplyLimit {
		return "", errTunnelReply
	}
	var reply struct {
		Ticket string `json:"ticket"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&reply) != nil || len(reply.Ticket) != tunnelTicketLength {
		return "", errTunnelReply
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return "", errTunnelReply
	}
	return reply.Ticket, nil
}

func (e tunnelEndpoint) upgrade(ctx context.Context, dialer *egress.Dialer, target *url.URL, credential, ticket string) (net.Conn, error) {
	address := target.Host
	scheme := "ws"
	if target.Port() == "" {
		address = net.JoinHostPort(target.Hostname(), map[string]string{"http": "80", "https": "443"}[target.Scheme])
	}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, errors.New("the server could not be reached")
	}
	raw := conn
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(cmp.Or(e.upgradeTimeout, tunnelUpgradeTimeout)))
	if target.Scheme == "https" {
		scheme = "wss"
		config := &tls.Config{MinVersion: tls.VersionTLS12}
		if e.tlsConfig != nil {
			config = e.tlsConfig.Clone()
		}
		config.ServerName = target.Hostname()
		secured := tls.Client(conn, config)
		if err := secured.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, errTunnelCertificate
		}
		conn = secured
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+credential)
	header.Set("X-Taskto-Tunnel-Ticket", ticket)
	config := &websocket.Config{
		Location: &url.URL{Scheme: scheme, Host: target.Host, Path: "/node/tunnel"},
		Origin:   &url.URL{},
		Version:  websocket.ProtocolVersionHybi13,
		Header:   header,
	}
	bounded := &budgetConn{Conn: conn}
	bounded.left.Store(tunnelUpgradeResponseLimit)
	ws, err := websocket.NewClient(config, bounded)
	if err != nil {
		_ = conn.Close()
		return nil, errTunnelRefused
	}
	bounded.left.Store(-1)
	_ = conn.SetDeadline(time.Time{})
	return newTunnelConn(ws), nil
}

type budgetConn struct {
	net.Conn
	left atomic.Int64
}

func (c *budgetConn) Read(p []byte) (int, error) {
	left := c.left.Load()
	if left < 0 {
		return c.Conn.Read(p)
	}
	if left == 0 {
		return 0, errTunnelReply
	}
	n, err := c.Conn.Read(p[:min(int64(len(p)), left)])
	c.left.Add(-int64(n))
	return n, err
}

func tunnelJitter(d time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(d/5)+1))
	if err != nil {
		return d
	}
	return d - time.Duration(n.Int64())
}

type gateTunnel struct {
	load   func() (gateRecord, recordState)
	dial   func(context.Context, gateRecord) (net.Conn, error)
	sleep  func(context.Context, time.Duration)
	jitter func(time.Duration) time.Duration
	report func(string)
	idle   time.Duration
}

func (g gateTunnel) run(ctx context.Context, peer net.Conn) error {
	delay := tunnelBackoffMin
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		record, state := g.load()
		switch state {
		case recordUnknown:
			g.report("the pairing record is not usable: run taskto node uninstall, then install and pair again")
			<-ctx.Done()
			return ctx.Err()
		case recordUnpaired, recordBusy:
			g.sleep(ctx, tunnelPollInterval)
			continue
		}
		tunnel, err := g.dial(ctx, record)
		if err == nil {
			if err := sendPinFrame(peer, record.account, g.idle); err != nil {
				_ = tunnel.Close()
				return err
			}
			return pipeTunnel(ctx, tunnel, peer, g.idle)
		}
		if errors.Is(err, errTunnelProtocol) {
			g.report("the server needs another version of taskto: update taskto on this computer, then run taskto node install")
			<-ctx.Done()
			return ctx.Err()
		}
		g.sleep(ctx, g.jitter(delay))
		delay = min(delay*2, tunnelBackoffMax)
	}
}

func sendPinFrame(peer net.Conn, account cliowner.Account, within time.Duration) error {
	if err := peer.SetWriteDeadline(time.Now().Add(within)); err != nil {
		return err
	}
	if _, err := peer.Write(encodePinFrame(account)); err != nil {
		return err
	}
	return peer.SetWriteDeadline(time.Time{})
}

func pipeTunnel(ctx context.Context, tunnel, peer net.Conn, idle time.Duration) error {
	stop := context.AfterFunc(ctx, func() {
		_ = tunnel.Close()
		_ = peer.Close()
	})
	defer stop()
	ends := make(chan error, 2)
	go func() { ends <- copyFromTunnel(peer, tunnel, idle) }()
	go func() { _, err := io.Copy(tunnel, peer); ends <- err }()
	first := <-ends
	_ = tunnel.Close()
	_ = peer.Close()
	return errors.Join(errTunnelEnded, first, <-ends)
}

func copyFromTunnel(dst, tunnel net.Conn, idle time.Duration) error {
	buf := make([]byte, tunnelFrameLimit)
	for {
		if err := tunnel.SetReadDeadline(time.Now().Add(idle)); err != nil {
			return err
		}
		n, err := tunnel.Read(buf)
		if n > 0 {
			if werr := dst.SetWriteDeadline(time.Now().Add(idle)); werr != nil {
				return werr
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if err != nil {
			return err
		}
	}
}
