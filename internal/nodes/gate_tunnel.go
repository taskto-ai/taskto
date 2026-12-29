package nodes

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
)

const (
	tunnelIdleLimit            = 90 * time.Second
	tunnelUpgradeTimeout       = 15 * time.Second
	tunnelPollInterval         = 2 * time.Second
	tunnelBackoffMin           = time.Second
	tunnelBackoffMax           = time.Minute
	tunnelReplyLimit           = 512
	tunnelStableRun            = time.Minute
	tunnelUpgradeResponseLimit = 16 << 10
	tunnelTicketLength         = 22
	tunnelRefusalLimit         = 512
)

var (
	errTunnelProtocol    = errors.New("the server does not speak this protocol version")
	errTunnelRefused     = errors.New("the server refused the connection")
	errTunnelReply       = errors.New("invalid server reply")
	errTunnelEnded       = errors.New("the tunnel ended")
	errTunnelCertificate = errors.New("the server's certificate was refused")

	errTunnelRevoked      = errors.New("the server says this computer was removed")
	errTunnelAccountOff   = errors.New("the server says this computer's account is disabled")
	errTunnelNoWorkspaces = errors.New("the server says this computer is not accepted yet, or serves no workspace")
	errTunnelUnknown      = fmt.Errorf("%w: it does not know this computer", errTunnelRefused)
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
	ticket, node, err := registerTunnel(ctx, client, record)
	if err != nil {
		return nil, err
	}
	tunnel, err := e.upgrade(ctx, dialer, target, record.credential, ticket)
	if err != nil {
		return nil, err
	}
	tunnel.node = node
	return tunnel, nil
}

func registerTunnel(ctx context.Context, client *http.Client, record gateRecord) (string, int64, error) {
	body, err := json.Marshal(map[string]any{"protocol": pairProtocol, "version": GateVersion})
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(record.server, "/")+"/node/connect", bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "Bearer "+record.credential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, errors.New("the server could not be reached")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUpgradeRequired {
		return "", 0, errTunnelProtocol
	}
	if resp.StatusCode == http.StatusForbidden {
		return "", 0, typedRefusal(resp)
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", 0, errTunnelUnknown
	}
	if resp.StatusCode != http.StatusCreated {
		return "", 0, errTunnelRefused
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, tunnelReplyLimit+1))
	if err != nil || len(data) > tunnelReplyLimit {
		return "", 0, errTunnelReply
	}
	var reply struct {
		Ticket string `json:"ticket"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&reply) != nil || len(reply.Ticket) != tunnelTicketLength {
		return "", 0, errTunnelReply
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return "", 0, errTunnelReply
	}
	return reply.Ticket, namedNode(resp.Header), nil
}

func namedNode(header http.Header) int64 {
	given := header.Values(nodeHeader)
	if len(given) != 1 {
		return 0
	}
	node, err := strconv.ParseInt(given[0], 10, 64)
	if err != nil || node <= 0 || strconv.FormatInt(node, 10) != given[0] {
		return 0
	}
	return node
}

func nodeOf(tunnel net.Conn) int64 {
	if conn, ok := tunnel.(*tunnelConn); ok {
		return conn.node
	}
	return 0
}

func typedRefusal(resp *http.Response) error {
	if mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		return errTunnelRefused
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, tunnelRefusalLimit+1))
	if err != nil || len(data) > tunnelRefusalLimit {
		return errTunnelRefused
	}
	if !utf8.Valid(data) {
		return errTunnelRefused
	}
	code, ok := refusalCode(data)
	if !ok {
		return errTunnelRefused
	}
	switch code {
	case string(apierr.CodeNodeRevoked):
		return errTunnelRevoked
	case string(apierr.CodeNodesDisabled):
		return errTunnelAccountOff
	case string(apierr.CodeNodeNoWorkspaces):
		return errTunnelNoWorkspaces
	}
	return errTunnelRefused
}

func refusalCode(data []byte) (string, bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	if open, err := d.Token(); err != nil || open != json.Delim('{') {
		return "", false
	}
	seen := map[string]bool{}
	var code string
	for d.More() {
		keyToken, err := d.Token()
		key, isKey := keyToken.(string)
		if err != nil || !isKey || seen[key] {
			return "", false
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return "", false
		}
		switch key {
		case "error", "code":
			var text string
			if len(value) == 0 || value[0] != '"' || json.Unmarshal(value, &text) != nil {
				return "", false
			}
			if key == "code" {
				code = text
			}
		case "params":
			if len(value) == 0 || value[0] != '{' {
				return "", false
			}
		default:
			return "", false
		}
	}
	if closing, err := d.Token(); err != nil || closing != json.Delim('}') {
		return "", false
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}
	if !seen["error"] || !seen["code"] {
		return "", false
	}
	return code, true
}

func (e tunnelEndpoint) upgrade(ctx context.Context, dialer *egress.Dialer, target *url.URL, credential, ticket string) (*tunnelConn, error) {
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
	header.Set(queueHeader, strconv.Itoa(linkInboxLimit))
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
	load     func() (gateRecord, recordState)
	dial     func(context.Context, gateRecord) (net.Conn, error)
	sleep    func(context.Context, time.Duration)
	jitter   func(time.Duration) time.Duration
	report   func(string)
	now      func() time.Time
	idle     time.Duration
	limits   linkLimits
	ops      gateOperations
	relay    *gateRelay
	status   *gateStatusKeeper
	recovery string
}

const protectedRecovery = "run taskto node uninstall, then install and pair again"

func (g gateTunnel) recoverBy() string {
	if g.recovery != "" {
		return g.recovery
	}
	return protectedRecovery
}

func (g gateTunnel) run(ctx context.Context, peer net.Conn) error {
	link := newGateLink(peer, g.idle, g.limits)
	link.ops = g.ops
	if g.relay != nil {
		link.ops = g.relay.operations(link.pinned)
	}
	linkCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stopStatus := make(chan struct{})
	defer close(stopStatus)
	go g.status.keep(stopStatus)
	readEnd := make(chan error, 1)
	go func() {
		err := link.readLoop(linkCtx)
		link.writer.refuse()
		cancel(err)
		_ = peer.Close()
		readEnd <- err
	}()
	err := g.loop(linkCtx, link)
	_ = peer.Close()
	err = errors.Join(err, <-readEnd)
	link.workers.Wait()
	return err
}

func (g gateTunnel) loop(ctx context.Context, link *gateLink) error {
	now := g.now
	if now == nil {
		now = time.Now
	}
	delay := tunnelBackoffMin
	var pinned *gatePin
	told := map[error]bool{}
	waiting := false
	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		record, state := g.load()
		switch state {
		case recordUnknown:
			g.status.note("", TunnelRecordUnusable)
			g.report("the pairing record is not usable: " + g.recoverBy())
			<-ctx.Done()
			return context.Cause(ctx)
		case recordUnpaired, recordBusy:
			if state == recordUnpaired {
				g.status.note("", TunnelUnpaired)
			}
			g.sleep(ctx, tunnelPollInterval)
			continue
		}
		if pinned != nil && *pinned != pinOf(record) {
			return errGateAccountChanged
		}
		if !waiting {
			g.status.note(record.server, TunnelConnecting)
		}
		tunnel, err := g.dial(ctx, record)
		if err != nil {
			code := dialFailureCode(err)
			waiting = waiting || code == TunnelNoWorkspaces
			if waiting && errors.Is(err, errTunnelUnknown) {
				code = TunnelNoWorkspaces
			}
			g.status.note(record.server, code)
			if errors.Is(err, errTunnelProtocol) {
				g.report("the server needs another version of taskto: update taskto on this computer, then run taskto node install")
				<-ctx.Done()
				return context.Cause(ctx)
			}
			if errors.Is(err, errTunnelRevoked) {
				if pinned == nil {
					if err := link.sendPin(pinOf(record)); err != nil {
						return err
					}
				}
				if err := link.sendStop(); err != nil {
					return err
				}
				g.report("the server says this computer was removed: " + g.recoverBy())
				<-ctx.Done()
				return context.Cause(ctx)
			}
			if errors.Is(err, errTunnelNoWorkspaces) && !told[err] {
				if pinned == nil {
					pin := pinOf(record)
					if err := link.sendPin(pin); err != nil {
						return err
					}
					pinned = &pin
				}
				if err := link.sendNoGrant(); err != nil {
					return err
				}
			}
			if (errors.Is(err, errTunnelAccountOff) || errors.Is(err, errTunnelNoWorkspaces)) && !told[err] {
				told[err] = true
				g.report(err.Error() + "; it connects by itself once that changes")
			}
			g.sleep(ctx, g.jitter(delay))
			delay = min(delay*2, tunnelBackoffMax)
			continue
		}
		clear(told)
		waiting = false
		g.status.connected(record.server, nodeOf(tunnel))
		if pinned == nil {
			pin := pinOf(record)
			if err := link.sendPin(pin); err != nil {
				_ = tunnel.Close()
				return err
			}
			pinned = &pin
		}
		lived, err := link.carry(ctx, tunnel, now)
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		g.status.note(record.server, TunnelRetrying)
		if err != nil {
			return err
		}
		if lived >= tunnelStableRun {
			delay = tunnelBackoffMin
		}
		g.sleep(ctx, g.jitter(tunnelBackoffMin))
		delay = min(delay*2, tunnelBackoffMax)
	}
}

func dialFailureCode(err error) TunnelCode {
	switch {
	case errors.Is(err, errTunnelProtocol):
		return TunnelProtocol
	case errors.Is(err, errTunnelRevoked):
		return TunnelRevoked
	case errors.Is(err, errTunnelAccountOff):
		return TunnelAccountOff
	case errors.Is(err, errTunnelNoWorkspaces):
		return TunnelNoWorkspaces
	}
	return TunnelRetrying
}
