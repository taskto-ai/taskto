// Package oauthbroker implements the unmounted HTTP handoff for a single OAuth provider.
package oauthbroker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"taskto.ai/taskto/internal/oauthhandoff"
)

// Provider is configured by the broker operator, never by an HTTP caller.
// Exchange must bound its own upstream response and must not expose provider errors.
type Provider interface {
	AuthorizationURL(state, challenge string) string
	Exchange(ctx context.Context, code, verifier string) ([]byte, error)
}

type Handler struct {
	store    *oauthhandoff.Store
	provider Provider
}

func New(store *oauthhandoff.Store, provider Provider) *Handler {
	return &Handler{store: store, provider: provider}
}

// ServeHTTP exposes only these fixed paths. It is not mounted by the TaskTo server.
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
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) {
	// No caller-supplied provider, callback, or other parameters are accepted.
	if r.URL.RawQuery != "" || r.ContentLength > 0 || len(r.TransferEncoding) != 0 {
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
	// A configured provider must return a bounded HTTPS URL.
	u, err := url.Parse(authURL)
	if err != nil || len(authURL) > 4096 || u.Scheme != "https" || u.Host == "" || u.User != nil {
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
	// ParseQuery rejects malformed escaping; duplicates are never accepted.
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

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
