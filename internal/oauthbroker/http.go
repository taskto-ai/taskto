package oauthbroker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/oauthhandoff"
	"taskto.ai/taskto/internal/ratelimit"
)

type Provider interface {
	AuthorizationURL(state, challenge string) string
	Exchange(ctx context.Context, code, verifier string) ([]byte, error)
}

type Refresher interface {
	Refresh(ctx context.Context, refreshToken string) ([]byte, error)
}

const (
	refreshBodyLimit      = 40 << 10
	refreshTokenLimit     = 16 << 10
	refreshAddressLimit   = 60
	refreshTotalLimit     = 1200
	refreshWindow         = time.Minute
	refreshConcurrency    = 16
	upstreamPerAddress    = 4
	refreshUpstreamBudget = 15 * time.Second
	refreshResultLimit    = 32 << 10
	startAddressLimit     = 30
	StartTotalLimit       = 300
	callbackAddressLimit  = 60
	callbackTotalLimit    = 600
	resultAddressLimit    = 240
	resultTotalLimit      = 6000
)

func MinCapacity(lifetime time.Duration) int {
	minutes := int((lifetime + refreshWindow - 1) / refreshWindow)
	return StartTotalLimit * (max(minutes, 1) + 1)
}

type Options struct {
	TrustedProxies []netip.Prefix
	Now            func() time.Time
	Instances      *Instances
}

type gate struct {
	byAddress *ratelimit.Limiter
	total     *ratelimit.Limiter
}

func newGate(perAddress, total int, now func() time.Time) gate {
	return gate{byAddress: ratelimit.New(perAddress, refreshWindow, now), total: ratelimit.New(total, refreshWindow, now)}
}

func (g gate) admit(key string) (time.Time, reason, time.Duration, bool) {
	held, ok, wait := g.total.Reserve("all")
	if !ok {
		return time.Time{}, limitedTotal, wait, false
	}
	if ok, wait := g.byAddress.Take(key); !ok {
		held.Give()
		return time.Time{}, limitedAddress, wait, false
	}
	return held.At(), 0, 0, true
}

type upstream struct {
	mu        sync.Mutex
	used      int
	byAddress map[string]int
}

func (u *upstream) acquire(key string) (release func(), ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.used >= refreshConcurrency || u.byAddress[key] >= upstreamPerAddress {
		return nil, false
	}
	u.used++
	u.byAddress[key]++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.used--
		if u.byAddress[key]--; u.byAddress[key] <= 0 {
			delete(u.byAddress, key)
		}
	}, true
}

type Handler struct {
	store        *oauthhandoff.Store
	provider     Provider
	refresher    Refresher
	trusted      []netip.Prefix
	refreshGate  gate
	startGate    gate
	callbackGate gate
	resultGate   gate
	upstream     *upstream
	instances    *Instances
	metrics      Metrics
}

func New(store *oauthhandoff.Store, provider Provider) *Handler {
	return NewWithOptions(store, provider, Options{})
}

func NewWithOptions(store *oauthhandoff.Store, provider Provider, opts Options) *Handler {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	h := newHandler(store, provider, now)
	h.trusted = opts.TrustedProxies
	h.instances = opts.Instances
	return h
}

func newHandler(store *oauthhandoff.Store, provider Provider, now func() time.Time) *Handler {
	h := &Handler{
		store:        store,
		provider:     provider,
		startGate:    newGate(startAddressLimit, StartTotalLimit, now),
		callbackGate: newGate(callbackAddressLimit, callbackTotalLimit, now),
		resultGate:   newGate(resultAddressLimit, resultTotalLimit, now),
		upstream:     &upstream{byAddress: map[string]int{}},
	}
	if r, ok := provider.(Refresher); ok {
		h.refresher = r
		h.refreshGate = newGate(refreshAddressLimit, refreshTotalLimit, now)
	}
	return h
}

func (h *Handler) Metrics() http.Handler { return &h.metrics }

func (h *Handler) admitted(w http.ResponseWriter, g gate, rt route, key string) (time.Time, bool) {
	at, why, wait, ok := g.admit(key)
	if !ok {
		h.refuse(w, rt, why, wait)
		return time.Time{}, false
	}
	return at, true
}

func (h *Handler) refuse(w http.ResponseWriter, rt route, why reason, wait time.Duration) {
	h.metrics.count(rt, why)
	switch why {
	case limitedAddress, limitedTotal:
		tooMany(w, wait)
	case unauthorized:
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", reasonStatus[why])
	case upstreamBusy:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "unavailable", reasonStatus[why])
	default:
		http.Error(w, "unavailable", reasonStatus[why])
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch {
	case r.URL.Path == "/start" && r.Method == http.MethodPost:
		h.authorized(routeStart, h.start)(w, r)
	case r.URL.Path == "/callback" && r.Method == http.MethodGet:
		h.callback(w, r)
	case r.URL.Path == "/result" && r.Method == http.MethodPost:
		h.authorized(routeResult, h.result)(w, r)
	case r.URL.Path == "/refresh" && r.Method == http.MethodPost && h.refresher != nil:
		h.authorized(routeRefresh, h.refresh)(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) {
	admittedAt, ok := h.admitted(w, h.startGate, routeStart, h.clientKey(r))
	if !ok {
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		h.refuse(w, routeStart, unavailable, 0)
		return
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	state, poll, err := h.store.StartAt(verifier, admittedAt)
	if err != nil {
		why := unavailable
		if errors.Is(err, oauthhandoff.ErrFull) {
			why = storeFull
		}
		h.refuse(w, routeStart, why, 0)
		return
	}
	authURL := h.provider.AuthorizationURL(state, base64.RawURLEncoding.EncodeToString(sum[:]))
	u, err := url.Parse(authURL)
	if err != nil || len(authURL) > 4096 || u.Scheme != "https" || u.Host == "" || u.User != nil {
		h.store.Discard(poll)
		h.refuse(w, routeStart, unavailable, 0)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		AuthorizationURL string `json:"authorization_url"`
		Poll             string `json:"poll"`
	}{authURL, poll})
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	key := h.clientKey(r)
	if _, ok := h.admitted(w, h.callbackGate, routeCallback, key); !ok {
		return
	}
	if len(r.URL.RawQuery) > 8192 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["error"]) > 1 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	release, ok := h.upstream.acquire(key)
	if !ok {
		h.refuse(w, routeCallback, upstreamBusy, 0)
		return
	}
	defer release()
	claim, verifier, err := h.store.Claim(q.Get("state"))
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	result := []byte(`{"error":"authorization_failed"}`)
	code := q.Get("code")
	if code != "" && len(code) <= 4096 && q.Get("error") == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		data, exchangeErr := h.provider.Exchange(ctx, code, verifier)
		cancel()
		if exchangeErr == nil && len(data) > 0 && len(data) <= 32<<10 && json.Valid(data) {
			result = data
		}
	}
	if err := h.store.Complete(claim, result); err != nil {
		h.refuse(w, routeCallback, unavailable, 0)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><title>TaskTo</title><p>You may close this window and return to TaskTo.</p>")
}

func (h *Handler) result(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.admitted(w, h.resultGate, routeResult, h.clientKey(r)); !ok {
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var body struct {
		Poll string `json:"poll"`
	}
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF || strings.TrimSpace(body.Poll) != body.Poll {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	data, err := h.store.Consume(body.Poll)
	switch {
	case errors.Is(err, oauthhandoff.ErrPending):
		w.WriteHeader(http.StatusAccepted)
	case err != nil:
		http.Error(w, "invalid request", http.StatusBadRequest)
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	key := h.clientKey(r)
	if _, ok := h.admitted(w, h.refreshGate, routeRefresh, key); !ok {
		return
	}
	if r.URL.RawQuery != "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, refreshBodyLimit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF || body.RefreshToken == "" || len(body.RefreshToken) > refreshTokenLimit {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	release, ok := h.upstream.acquire(key)
	if !ok {
		h.refuse(w, routeRefresh, upstreamBusy, 0)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), refreshUpstreamBudget)
	defer cancel()
	data, err := h.refresher.Refresh(ctx, body.RefreshToken)
	switch {
	case errors.Is(err, ErrGoogleGrantRefused):
		writeJSON(w, http.StatusBadRequest, struct {
			Error string `json:"error"`
		}{"invalid_grant"})
	case err != nil || len(data) == 0 || len(data) > refreshResultLimit || !json.Valid(data):
		h.refuse(w, routeRefresh, providerUnreachable, 0)
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
	http.Error(w, "too many requests", http.StatusTooManyRequests)
}

func (h *Handler) clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.WithZone("").Unmap()
	if h.isTrusted(addr) {
		addr = h.forwarded(r.Header.Values("X-Forwarded-For"), addr)
	}
	if addr.Is6() {
		prefix, _ := addr.Prefix(64)
		return prefix.String()
	}
	return addr.String()
}

func (h *Handler) isTrusted(addr netip.Addr) bool {
	for _, p := range h.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (h *Handler) forwarded(fields []string, peer netip.Addr) netip.Addr {
	for i := len(fields) - 1; i >= 0; i-- {
		entries := strings.Split(fields[i], ",")
		for j := len(entries) - 1; j >= 0; j-- {
			entry := strings.TrimSpace(entries[j])
			addr, err := netip.ParseAddr(entry)
			if err != nil {
				return peer
			}
			addr = addr.WithZone("").Unmap()
			if !h.isTrusted(addr) {
				return addr
			}
		}
	}
	return peer
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
