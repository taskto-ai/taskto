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
	refreshUpstreamBudget = 15 * time.Second
	refreshResultLimit    = 32 << 10
)

type Handler struct {
	store       *oauthhandoff.Store
	provider    Provider
	refresher   Refresher
	byAddress   *ratelimit.Limiter
	total       *ratelimit.Limiter
	refreshSlot chan struct{}
}

func New(store *oauthhandoff.Store, provider Provider) *Handler {
	return newHandler(store, provider, time.Now)
}

func newHandler(store *oauthhandoff.Store, provider Provider, now func() time.Time) *Handler {
	h := &Handler{store: store, provider: provider}
	if r, ok := provider.(Refresher); ok {
		h.refresher = r
		h.byAddress = ratelimit.New(refreshAddressLimit, refreshWindow, now)
		h.total = ratelimit.New(refreshTotalLimit, refreshWindow, now)
		h.refreshSlot = make(chan struct{}, refreshConcurrency)
	}
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch {
	case r.URL.Path == "/start" && r.Method == http.MethodPost:
		h.start(w, r)
	case r.URL.Path == "/callback" && r.Method == http.MethodGet:
		h.callback(w, r)
	case r.URL.Path == "/result" && r.Method == http.MethodPost:
		h.result(w, r)
	case r.URL.Path == "/refresh" && r.Method == http.MethodPost && h.refresher != nil:
		h.refresh(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	state, poll, err := h.store.Start(verifier)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	authURL := h.provider.AuthorizationURL(state, base64.RawURLEncoding.EncodeToString(sum[:]))
	u, err := url.Parse(authURL)
	if err != nil || len(authURL) > 4096 || u.Scheme != "https" || u.Host == "" || u.User != nil {
		h.store.Discard(poll)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		AuthorizationURL string `json:"authorization_url"`
		Poll             string `json:"poll"`
	}{authURL, poll})
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	if len(r.URL.RawQuery) > 8192 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["error"]) > 1 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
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
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><title>TaskTo</title><p>You may close this window and return to TaskTo.</p>")
}

func (h *Handler) result(w http.ResponseWriter, r *http.Request) {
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
	if ok, wait := h.byAddress.Take(clientKey(r)); !ok {
		tooMany(w, wait)
		return
	}
	if ok, wait := h.total.Take("all"); !ok {
		tooMany(w, wait)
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
	select {
	case h.refreshSlot <- struct{}{}:
		defer func() { <-h.refreshSlot }()
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), refreshUpstreamBudget)
	defer cancel()
	data, err := h.refresher.Refresh(ctx, body.RefreshToken)
	switch {
	case errors.Is(err, ErrGoogleGrantRefused):
		writeJSON(w, http.StatusBadRequest, struct {
			Error string `json:"error"`
		}{"invalid_grant"})
	case err != nil || len(data) == 0 || len(data) > refreshResultLimit || !json.Valid(data):
		http.Error(w, "unavailable", http.StatusBadGateway)
	default:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
	http.Error(w, "too many requests", http.StatusTooManyRequests)
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is6() {
		prefix, _ := addr.Prefix(64)
		return prefix.String()
	}
	return addr.String()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
