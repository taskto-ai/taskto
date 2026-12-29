package nodes

import (
	"bufio"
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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/ratelimit"
)

const (
	connectBodyWait   = 10 * time.Second
	tunnelHealthLimit = 4 << 10
	tunnelHealthWait  = 5 * time.Second
	tunnelPoll        = 5 * time.Second
	tunnelTouchEvery  = time.Minute
	doctorEvery       = 15 * time.Minute
	tunnelPingAfter   = 30 * time.Second
	tunnelPingWait    = 10 * time.Second
	tunnelUpgradeWait = 15 * time.Second
	maxUpgrades       = 64
	credentialLength  = 43
)

const nodeLive = `confirmed_at IS NOT NULL AND removed_at IS NULL AND identity=(SELECT u.cli_identity FROM users u WHERE u.id=nodes.user_id AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)) AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=nodes.id AND w.user_id=nodes.user_id)`

var errBadHealth = errors.New("nodes: the node's reply is not a health answer")

const (
	nodeHeader  = "X-Taskto-Node"
	queueHeader = "X-Taskto-Tunnel-Queue"
)

type TunnelTicket struct {
	Ticket string `json:"ticket"`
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

func (s *Service) CloseTerminals() {
	if s.desk != nil {
		s.desk.hub.Close()
	}
}

func (s *Service) Close() error {
	s.CloseTerminals()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.home.shutdown()
	err := s.reg.Close()
	s.work.Wait()
	return err
}

func (s *Service) Client(user, node int64) *NodeClient { return s.reg.Client(user, node) }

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

type nodePeer struct {
	node     int64
	user     int64
	identity string
	epochs   lossEpochs
}

const userLossEpoch = `(SELECT u.node_loss_epoch FROM users u WHERE u.id=nodes.user_id)`

const sameEpochs = ` AND loss_epoch=? AND ` + userLossEpoch + `=?`

func (s *Service) connectable(ctx context.Context, credential string) (nodePeer, error) {
	var p nodePeer
	err := s.db.QueryRowContext(ctx, `SELECT id,user_id,identity,loss_epoch,`+userLossEpoch+` FROM nodes WHERE credential_hash=? AND `+nodeLive, s.key.MAC("node credential v1", []byte(credential))).Scan(&p.node, &p.user, &p.identity, &p.epochs.node, &p.epochs.user)
	if errors.Is(err, sql.ErrNoRows) {
		return nodePeer{}, ErrRefused
	}
	return p, err
}

func (s *Service) refusal(ctx context.Context, credential string) error {
	var removed, confirmed, sameAccount, accountOff, granted bool
	err := s.db.QueryRowContext(ctx, `SELECT n.removed_at IS NOT NULL, n.confirmed_at IS NOT NULL, n.identity=u.cli_identity,
		u.disabled_at IS NOT NULL OR EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id),
		EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id)
		FROM nodes n JOIN users u ON u.id=n.user_id WHERE n.credential_hash=?`, s.key.MAC("node credential v1", []byte(credential))).Scan(&removed, &confirmed, &sameAccount, &accountOff, &granted)
	switch {
	case err != nil, !sameAccount:
		return ErrRefused
	case removed:
		return errNodeRevoked
	case !confirmed && accountOff:
		return ErrRefused
	case accountOff:
		return errNodeAccountOff
	case !confirmed, !granted:
		return errNodeNoWorkspaces
	}
	return ErrRefused
}

func (s *Service) liveAt(ctx context.Context, node, user int64, epochs lossEpochs) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id=? AND user_id=? AND `+nodeLive+sameEpochs, node, user, epochs.node, epochs.user).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) holds(ctx context.Context, node, user int64, epochs lossEpochs) bool {
	live, err := s.liveAt(ctx, node, user, epochs)
	return live && err == nil
}

func (s *Service) userEpoch(user int64) (int64, bool) {
	var epoch int64
	err := s.db.QueryRowContext(context.Background(), `SELECT node_loss_epoch FROM users WHERE id=?`, user).Scan(&epoch)
	return epoch, err == nil
}

func (s *Service) nodeEpochs(nodes []int64) map[int64]int64 {
	out := make(map[int64]int64, len(nodes))
	for _, node := range nodes {
		var epoch int64
		if s.db.QueryRowContext(context.Background(), `SELECT loss_epoch FROM nodes WHERE id=?`, node).Scan(&epoch) == nil {
			out[node] = epoch
		}
	}
	return out
}

func (s *Service) EndUser(user int64) {
	epoch, found := s.userEpoch(user)
	lost := s.reg.loseWhere(func(e *Reservation) bool { return e.user == user && (!found || e.epochs.user < epoch) })
	s.RevokeHome(user)
	closeAll(lost)
}

func (s *Service) EndNodes(nodes []int64) {
	epochs := s.nodeEpochs(nodes)
	closeAll(s.reg.loseWhere(func(e *Reservation) bool {
		epoch, found := epochs[e.node]
		return slices.Contains(nodes, e.node) && (!found || e.epochs.node < epoch)
	}))
}

func (s *Service) endLostNode(node int64, lost bool) {
	if lost {
		s.EndNodes([]int64{node})
	}
}

func closeAll(entries []*Reservation) {
	for _, e := range entries {
		_ = e.Close()
	}
}

func (s *Service) Recheck(user int64) {
	for _, e := range s.reg.ForUser(user) {
		var one int
		err := s.db.QueryRowContext(context.Background(), `SELECT 1 FROM nodes WHERE id=? AND user_id=? AND `+nodeLive, e.node, e.user).Scan(&one)
		if err != nil {
			s.closeAfterStopping(e)
		}
	}
	for _, target := range s.home.targetsOf(user) {
		if target.grant != nil {
			if _, err := s.boundedHomeRowAt(context.Background(), target.node, user, target.epochs); err != nil {
				s.home.revokeGrant(target.grant)
			}
			continue
		}
		if _, _, err := s.boundedHomeRow(context.Background(), target.node, user); err != nil {
			s.home.refuseIssuing()
		}
	}
}

func (s *Service) touch(ctx context.Context, node, user int64, epochs lossEpochs, address string) error {
	query, args := `UPDATE nodes SET last_seen_at=? WHERE id=? AND user_id=? AND `+nodeLive+sameEpochs, []any{s.now().UnixMilli(), node, user, epochs.node, epochs.user}
	if address != "" {
		query, args = `UPDATE nodes SET last_seen_at=?, last_address=? WHERE id=? AND user_id=? AND `+nodeLive+sameEpochs, []any{s.now().UnixMilli(), address, node, user, epochs.node, epochs.user}
	}
	return exactlyOne(s.db.ExecContext(ctx, query, args...))
}

var reportedVersion = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,100}$`)

func (s *Service) recordVersion(ctx context.Context, peer nodePeer, version string) {
	if !reportedVersion.MatchString(version) {
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE nodes SET version=? WHERE id=? AND user_id=? AND version<>? AND `+nodeLive+sameEpochs, version, peer.node, peer.user, version, peer.epochs.node, peer.epochs.user)
}

type roundTripper interface {
	RoundTrip(*http.Request) (*http.Response, error)
}

const (
	HomeConnectionHeader = "X-Taskto-Home-Connection"
	RestrictedHeader     = "X-Taskto-Restricted"
)

type nodeTraits struct{ home, restricted bool }

func saysOne(headers http.Header, name string) bool {
	values := headers.Values(name)
	return len(values) == 1 && values[0] == "1"
}

func fetchHealth(ctx context.Context, cc roundTripper, wait time.Duration) error {
	_, err := fetchNodeHealth(ctx, cc, wait)
	return err
}

func fetchNodeHealth(ctx context.Context, cc roundTripper, wait time.Duration) (nodeTraits, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	if err != nil {
		return nodeTraits{}, err
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		return nodeTraits{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, tunnelHealthLimit+1))
	if err != nil {
		return nodeTraits{}, err
	}
	if resp.StatusCode != http.StatusOK || len(body) > tunnelHealthLimit {
		return nodeTraits{}, errBadHealth
	}
	if !parseHealth(body) {
		return nodeTraits{}, errBadHealth
	}
	return nodeTraits{home: saysOne(resp.Header, HomeConnectionHeader), restricted: len(resp.Header.Values(RestrictedHeader)) > 0}, nil
}

type healthCLI struct {
	Found   *bool  `json:"found"`
	Version string `json:"version"`
}

func readHealthCLIs(raw []byte, h *cliworker.NodeHealth) bool {
	var in map[cliworker.CLI]healthCLI
	if err := cliworker.DecodeStrict(bytes.NewReader(raw), tunnelHealthLimit, &in); err != nil {
		return false
	}
	h.CLIs = make(map[cliworker.CLI]cliworker.NodeCLI, len(in))
	for cli, c := range in {
		if c.Found == nil {
			return false
		}
		h.CLIs[cli] = cliworker.NodeCLI{Found: *c.Found, Version: c.Version}
	}
	return true
}

func readHealthField(key string, raw []byte, h *cliworker.NodeHealth) bool {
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
	case "previous":
		return json.Unmarshal(raw, &h.Previous) == nil && h.Previous != ""
	case "boot":
		target = &h.Boot
	case "allow_unprompted":
		target = &h.AllowUnprompted
	case "clis":
		return readHealthCLIs(raw, h)
	default:
		return false
	}
	return json.Unmarshal(raw, target) == nil
}

func parseHealth(body []byte) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	var h cliworker.NodeHealth
	seen := make(map[string]bool, 7)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		seen[key] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || !readHealthField(key, raw, &h) {
			return false
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	delete(seen, "previous")
	return errors.Is(err, io.EOF) && len(seen) == 7 && h.Protocol == pairProtocol && h.Check() == nil
}

func (s *Service) tunnelRoutes(mux *http.ServeMux) {
	limit := ratelimit.New(120, time.Minute, time.Now)
	mux.HandleFunc("POST /node/connect", func(w http.ResponseWriter, r *http.Request) {
		if !s.admit() {
			shuttingDown(w)
			return
		}
		defer s.work.Done()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.bodyWait))
		peer, ok := s.nodeRequest(w, r, limit, true)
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
		if req.Protocol != pairProtocol {
			apierr.Write(w, http.StatusUpgradeRequired, apierr.CodeNodeProtocol, "unsupported protocol")
			return
		}
		entry, ticket, err := s.reserve(r.Context(), peer)
		if err != nil {
			nodeFail(w, err)
			return
		}
		s.at("reserved")
		addr, _ := clientAddr(r)
		s.noteAddress(r.Context(), peer, addr)
		if err := s.touch(r.Context(), peer.node, peer.user, peer.epochs, addr); err != nil {
			_ = entry.Close()
			nodeFail(w, err)
			return
		}
		s.recordVersion(r.Context(), peer, req.Version)
		s.at("touched")
		if !entry.Open() {
			nodeFail(w, ErrRefused)
			return
		}
		s.work.Add(1)
		go s.serve(context.WithoutCancel(r.Context()), entry)
		w.Header().Set(nodeHeader, strconv.FormatInt(peer.node, 10))
		nodeJSON(w, http.StatusCreated, TunnelTicket{Ticket: ticket})
	})
	mux.HandleFunc("GET /node/tunnel", func(w http.ResponseWriter, r *http.Request) {
		if !s.admit() {
			shuttingDown(w)
			return
		}
		defer s.work.Done()
		peer, ok := s.nodeRequest(w, r, limit, false)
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
		entry := s.reg.Claim(peer.node, r.Header.Get("X-Taskto-Tunnel-Ticket"))
		if entry == nil {
			nodeFail(w, ErrRefused)
			return
		}
		s.at("claimed")
		joined := false
		unclaimed := false
		stop := make(chan struct{})
		defer close(stop)
		refuse := func() {
			if !joined && !unclaimed {
				unclaimed = true
				s.at("unclaiming")
				entry.Unclaim()
			}
			release()
		}
		defer func() {
			s.at("handler-ending")
			refuse()
			s.at("handler-ended")
		}()
		websocket.Server{Handler: func(ws *websocket.Conn) {
			joined = true
			if ws.SetDeadline(time.Time{}) != nil {
				_ = ws.Close()
				joined = false
				return
			}
			conn := newTunnelConn(ws)
			conn.window = windowFor(r.Header.Values(queueHeader))
			ok := s.holds(r.Context(), entry.node, entry.user, entry.epochs) && entry.Join(conn)
			release()
			if !ok {
				_ = conn.Close()
				_ = entry.Release()
				return
			}
			s.at("joined")
			select {
			case <-entry.done:
			case <-r.Context().Done():
				_ = entry.Release()
			}
		}}.ServeHTTP(deadlineHijacker{ResponseWriter: w, wait: s.upgradeWait, ctx: r.Context(), ended: entry.done, stop: stop, refused: refuse}, r)
	})
}

type deadlineHijacker struct {
	http.ResponseWriter
	wait  time.Duration
	ctx   context.Context
	ended <-chan struct{}
	stop  <-chan struct{}

	refused func()
}

var upgradeAccepted = []byte("HTTP/1.1 101 ")

type refusalConn struct {
	net.Conn
	refused func()
	started bool
}

func (c *refusalConn) Write(p []byte) (int, error) {
	if !c.started {
		c.started = true
		if !bytes.HasPrefix(p, upgradeAccepted) {
			c.refused()
		}
	}
	return c.Conn.Write(p)
}

func (c *refusalConn) Close() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
	return c.Conn.Close()
}

func (h deadlineHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacked, rw, err := h.ResponseWriter.(http.Hijacker).Hijack()
	if err != nil {
		return nil, nil, err
	}
	if hijacked.SetDeadline(time.Now().Add(h.wait)) != nil {
		_ = hijacked.Close()
	}
	conn := &refusalConn{Conn: hijacked, refused: h.refused}
	rw = bufio.NewReadWriter(rw.Reader, bufio.NewWriter(conn))
	go func() {
		select {
		case <-h.ended:
		case <-h.ctx.Done():
		case <-h.stop:
			return
		}
		_ = conn.SetDeadline(time.Now())
	}()
	return conn, rw, nil
}

func shuttingDown(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	http.Error(w, "shutting down", http.StatusServiceUnavailable)
}

func (s *Service) nodeRequest(w http.ResponseWriter, r *http.Request, limit *ratelimit.Limiter, typed bool) (nodePeer, bool) {
	for _, origin := range r.Header.Values("Origin") {
		if r.Method == http.MethodPost || origin != "" {
			nodeFail(w, ErrRefused)
			return nodePeer{}, false
		}
	}
	if _, key := clientAddr(r); !takeSlot(limit, key) {
		apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "too many requests")
		return nodePeer{}, false
	}
	credential, ok := nodeCredential(r)
	if !ok {
		nodeFail(w, ErrRefused)
		return nodePeer{}, false
	}
	peer, err := s.connectable(r.Context(), credential)
	if err != nil {
		if typed && errors.Is(err, ErrRefused) {
			err = s.refusal(r.Context(), credential)
		}
		nodeFail(w, err)
		return nodePeer{}, false
	}
	s.at("authenticated")
	return peer, true
}

func (s *Service) reserve(ctx context.Context, peer nodePeer) (*Reservation, string, error) {
	if !s.holds(ctx, peer.node, peer.user, peer.epochs) {
		return nil, "", ErrRefused
	}
	s.at("checked")
	var replace *Reservation
	if current := s.reg.Current(peer.node); current != nil {
		if peer.epochs.behind(current.epochs) {
			return nil, "", ErrRefused
		}
		if !current.epochs.behind(peer.epochs) {
			cc := current.Client()
			if cc == nil || fetchHealth(ctx, cc, s.health) == nil || ctx.Err() != nil {
				return nil, "", ErrTunnelBusy
			}
		}
		replace = current
	}
	return s.reg.reserveAt(peer.node, peer.user, peer.identity, peer.epochs, replace)
}

func tunnelClient(ctx context.Context, conn net.Conn, window int) (*http.ClientConn, error) {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{
		Protocols:   protocols,
		HTTP2:       &http.HTTP2Config{SendPingTimeout: tunnelPingAfter, PingTimeout: tunnelPingWait},
		DialContext: func(context.Context, string, string) (net.Conn, error) { return newWindowConn(conn, window), nil },
	}
	return transport.NewClientConn(ctx, "http", "node:80")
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
	cc, err := tunnelClient(ctx, conn, conn.window)
	if err != nil {
		return
	}
	defer cc.Close()
	type healthResult struct {
		traits nodeTraits
		err    error
		grace  time.Duration
		known  bool
	}
	health := make(chan healthResult, 1)
	go func() {
		client := &NodeClient{conn: cc, identity: e.identity, res: e}
		traits, err := fetchNodeHealth(ctx, client, s.health)
		result := healthResult{traits: traits, err: err}
		if err == nil {
			result.grace, result.known = fetchGrace(ctx, client, s.health)
		}
		health <- result
	}()
	tick := time.NewTicker(s.poll)
	defer tick.Stop()
	lastTouch := s.now()
	lastDoctor := lastTouch
	for {
		select {
		case result := <-health:
			s.at("publishing")
			if result.err != nil || !s.holds(ctx, e.node, e.user, e.epochs) || !e.setClient(cc, result.traits) {
				return
			}
			health = nil
			s.recordGrace(ctx, e.node, e.user, result.grace, result.known)
			s.queueWake(ctx, e.node, e.user)
			s.queueJobChecks(ctx, e.node, e.user)
			s.queueDoctor(e)
			s.queueModels(e.user, e.node)
			lastDoctor = s.now()
		case <-tick.C:
			live, err := s.liveAt(ctx, e.node, e.user, e.epochs)
			if err != nil {
				s.at("poll-read-failed")
			} else if !live {
				return
			}
			if health == nil && s.now().Sub(lastDoctor) >= doctorEvery {
				s.queueDoctor(e)
				lastDoctor = s.now()
			}
			if s.now().Sub(lastTouch) >= s.touchGap {
				s.at("keepalive")
				if err := s.touch(ctx, e.node, e.user, e.epochs, ""); errors.Is(err, ErrRefused) {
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
