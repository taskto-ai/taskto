package nodes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	nodeProtocol      = 1
	tunnelHealthLimit = 4 << 10
	tunnelHealthWait  = 5 * time.Second
	tunnelPoll        = 5 * time.Second
	tunnelTouchEvery  = time.Minute
	tunnelPingAfter   = 30 * time.Second
	tunnelPingWait    = 10 * time.Second
	maxUpgrades       = 64
	credentialLength  = 43
)

const nodeLive = `confirmed_at IS NOT NULL AND removed_at IS NULL AND identity=(SELECT u.cli_identity FROM users u WHERE u.id=nodes.user_id AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)) AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=nodes.id AND w.user_id=nodes.user_id)`

var errBadHealth = errors.New("nodes: the node's reply is not a health answer")

type TunnelTicket struct {
	Ticket string `json:"ticket"`
}

type nodeHealth struct {
	Protocol *int    `json:"protocol"`
	Version  *string `json:"version"`
	OS       *string `json:"os"`
	Arch     *string `json:"arch"`
}

func (h nodeHealth) valid() bool {
	if h.Protocol == nil || *h.Protocol != nodeProtocol {
		return false
	}
	for _, field := range []*string{h.Version, h.OS, h.Arch} {
		if field == nil || len(*field) > 100 {
			return false
		}
	}
	return true
}

func (s *Service) at(name string) {
	if s.step != nil {
		s.step(name)
	}
}

func (s *Service) admit() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.work.Add(1)
	return true
}

func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	err := s.reg.Close()
	s.work.Wait()
	return err
}

func (s *Service) Client(user, node int64) *http.ClientConn { return s.reg.Client(user, node) }

func nodeCredential(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	scheme, value, ok := strings.Cut(values[0], " ")
	if !ok || scheme != "Bearer" || len(value) != credentialLength {
		return "", false
	}
	if _, err := base64.RawURLEncoding.DecodeString(value); err != nil {
		return "", false
	}
	return value, true
}

func (s *Service) connectable(ctx context.Context, credential string) (int64, int64, error) {
	var id, user int64
	err := s.db.QueryRowContext(ctx, `SELECT id,user_id FROM nodes WHERE credential_hash=? AND `+nodeLive, s.key.MAC("node credential v1", []byte(credential))).Scan(&id, &user)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrRefused
	}
	return id, user, err
}

func (s *Service) alive(ctx context.Context, node, user int64) bool {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id=? AND user_id=? AND `+nodeLive, node, user).Scan(&one)
	return !errors.Is(err, sql.ErrNoRows)
}

func (s *Service) touch(ctx context.Context, node, user int64, address string) error {
	query, args := `UPDATE nodes SET last_seen_at=? WHERE id=? AND user_id=? AND `+nodeLive, []any{s.now().UnixMilli(), node, user}
	if address != "" {
		query, args = `UPDATE nodes SET last_seen_at=?, last_address=? WHERE id=? AND user_id=? AND `+nodeLive, []any{s.now().UnixMilli(), address, node, user}
	}
	return exactlyOne(s.db.ExecContext(ctx, query, args...))
}

func fetchHealth(ctx context.Context, cc *http.ClientConn, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	if err != nil {
		return err
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, tunnelHealthLimit+1))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || len(body) > tunnelHealthLimit {
		return errBadHealth
	}
	if !parseHealth(body) {
		return errBadHealth
	}
	return nil
}

func parseHealth(body []byte) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	var h nodeHealth
	seen := make(map[string]bool, 4)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		seen[key] = true
		var target any
		switch key {
		case "protocol":
			target = &h.Protocol
		case "version":
			target = &h.Version
		case "os":
			target = &h.OS
		case "arch":
			target = &h.Arch
		default:
			return false
		}
		if d.Decode(target) != nil {
			return false
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	return errors.Is(err, io.EOF) && h.valid()
}

func (s *Service) tunnelRoutes(mux *http.ServeMux) {
	limit := ratelimit.New(120, time.Minute, time.Now)
	mux.HandleFunc("POST /node/connect", func(w http.ResponseWriter, r *http.Request) {
		if !s.admit() {
			shuttingDown(w)
			return
		}
		defer s.work.Done()
		node, user, ok := s.nodeRequest(w, r, limit)
		if !ok {
			return
		}
		if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
			return
		}
		var req struct {
			Protocol int    `json:"protocol"`
			Version  string `json:"version"`
		}
		if !nodeDecode(w, r, &req, 4096) {
			return
		}
		if req.Protocol != nodeProtocol {
			apierr.Write(w, http.StatusUpgradeRequired, apierr.CodeNodeProtocol, "unsupported protocol")
			return
		}
		entry, ticket, err := s.reserve(r.Context(), node, user)
		if err != nil {
			nodeFail(w, err)
			return
		}
		s.at("reserved")
		addr, _ := clientAddr(r)
		if err := s.touch(r.Context(), node, user, addr); err != nil {
			_ = entry.Close()
			nodeFail(w, err)
			return
		}
		s.at("touched")
		if !entry.Open() {
			nodeFail(w, ErrRefused)
			return
		}
		s.work.Add(1)
		go s.serve(context.WithoutCancel(r.Context()), entry)
		nodeJSON(w, http.StatusCreated, TunnelTicket{Ticket: ticket})
	})
	mux.HandleFunc("GET /node/tunnel", func(w http.ResponseWriter, r *http.Request) {
		if !s.admit() {
			shuttingDown(w)
			return
		}
		defer s.work.Done()
		node, _, ok := s.nodeRequest(w, r, limit)
		if !ok {
			return
		}
		if _, ok := w.(http.Hijacker); !ok {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "upgrade needs HTTP/1.1")
			return
		}
		select {
		case s.upgrades <- struct{}{}:
		default:
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "busy")
			return
		}
		released := false
		release := func() {
			if !released {
				released = true
				<-s.upgrades
			}
		}
		defer release()
		entry := s.reg.Claim(node, r.Header.Get("X-Taskto-Tunnel-Ticket"))
		if entry == nil {
			nodeFail(w, ErrRefused)
			return
		}
		s.at("claimed")
		joined := false
		websocket.Server{Handler: func(ws *websocket.Conn) {
			joined = true
			conn := newTunnelConn(ws)
			ok := entry.Join(conn)
			release()
			if !ok {
				_ = conn.Close()
				return
			}
			select {
			case <-entry.done:
			case <-r.Context().Done():
				_ = entry.Release()
			}
		}}.ServeHTTP(w, r)
		if !joined {
			entry.Unclaim()
		}
	})
}

func shuttingDown(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	http.Error(w, "shutting down", http.StatusServiceUnavailable)
}

func (s *Service) nodeRequest(w http.ResponseWriter, r *http.Request, limit *ratelimit.Limiter) (int64, int64, bool) {
	for _, origin := range r.Header.Values("Origin") {
		if r.Method == http.MethodPost || origin != "" {
			nodeFail(w, ErrRefused)
			return 0, 0, false
		}
	}
	if _, key := clientAddr(r); !takeSlot(limit, key) {
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "too many requests")
		return 0, 0, false
	}
	credential, ok := nodeCredential(r)
	if !ok {
		nodeFail(w, ErrRefused)
		return 0, 0, false
	}
	node, user, err := s.connectable(r.Context(), credential)
	if err != nil {
		nodeFail(w, err)
		return 0, 0, false
	}
	s.at("authenticated")
	return node, user, true
}

func (s *Service) reserve(ctx context.Context, node, user int64) (*Reservation, string, error) {
	var replace *Reservation
	if current := s.reg.Current(node); current != nil {
		cc := current.Client()
		if cc == nil || fetchHealth(ctx, cc, s.health) == nil || ctx.Err() != nil {
			return nil, "", ErrTunnelBusy
		}
		replace = current
	}
	return s.reg.Reserve(node, user, replace)
}

func (s *Service) serve(base context.Context, e *Reservation) {
	defer s.work.Done()
	defer func() { _ = e.Release() }()
	select {
	case <-e.joined:
	case <-e.done:
		return
	}
	conn, ok := e.Conn().(*tunnelConn)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	go func() {
		select {
		case <-e.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{
		Protocols:   protocols,
		HTTP2:       &http.HTTP2Config{SendPingTimeout: tunnelPingAfter, PingTimeout: tunnelPingWait},
		DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
	}
	cc, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		return
	}
	defer cc.Close()
	health := make(chan error, 1)
	go func() { health <- fetchHealth(ctx, cc, s.health) }()
	tick := time.NewTicker(s.poll)
	defer tick.Stop()
	lastTouch := s.now()
	for {
		select {
		case err := <-health:
			if err != nil || !e.SetClient(cc) {
				return
			}
			health = nil
		case <-tick.C:
			if !s.alive(ctx, e.node, e.user) {
				return
			}
			if s.now().Sub(lastTouch) >= s.touchGap {
				s.at("keepalive")
				if err := s.touch(ctx, e.node, e.user, ""); errors.Is(err, ErrRefused) {
					return
				}
				lastTouch = s.now()
			}
		case <-conn.Done():
			return
		case <-ctx.Done():
			return
		}
	}
}

func takeSlot(limit *ratelimit.Limiter, key string) bool {
	ok, _ := limit.Take(key)
	return ok
}
