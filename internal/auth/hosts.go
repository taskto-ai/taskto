package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/hostaddr"
)

const maxOtherHosts = 20

type signInHosts struct {
	own     hostaddr.List
	address string
	refuse  atomic.Bool

	mu     sync.Mutex
	others []string
}

type SignInAddress struct {
	Address string `json:"address"`
	Host    string `json:"host"`
}

type signInHostError struct{ address, host string }

func (e *signInHostError) Error() string {
	return "sign in at the server's own address: " + e.address
}

func (e *signInHostError) params() apierr.Params {
	return apierr.Params{"address": e.address, "host": e.host}
}

func (h *signInHosts) foreign(host string) bool {
	return h.address != "" && !h.own.Accepts(host)
}

func (h *signInHosts) refuses(host string) bool { return h.refuse.Load() && h.foreign(host) }

func (h *signInHosts) refusal(host string) *signInHostError {
	return &signInHostError{address: h.address, host: cleanHost(host)}
}

func (h *signInHosts) check(host string) error {
	if !h.refuses(host) {
		return nil
	}
	h.note(host)
	return h.refusal(host)
}

func (h *signInHosts) note(host string) {
	if !h.foreign(host) {
		return
	}
	name := cleanHost(host)
	if name == "" {
		return
	}
	h.mu.Lock()
	known := len(h.others) >= maxOtherHosts || slices.Contains(h.others, name)
	if !known {
		h.others = append(h.others, name)
	}
	h.mu.Unlock()
	if !known {
		slog.Warn("a sign-in was used under a host name that isn't the server's own: list it in sign_in_hosts if it should be, or have people open the public URL (docs/install.md)",
			"host", name, "public_url", h.address, "refused", h.refuse.Load())
	}
}

func cleanHost(host string) string {
	a, ok := hostaddr.Parse(host)
	if !ok {
		return ""
	}
	return a.String()
}

func (s *Service) SetSignInHostCheck(mode string) { s.hosts.refuse.Store(mode == hostaddr.Refuse) }

func (s *Service) OtherSignInHosts() []string {
	s.hosts.mu.Lock()
	defer s.hosts.mu.Unlock()
	return slices.Clone(s.hosts.others)
}

func writeSignInHost(w http.ResponseWriter, status int, e *signInHostError) {
	apierr.Write(w, status, apierr.CodeSignInAddress, e.Error(), e.params())
}

func refusedHost(err error) (*signInHostError, bool) {
	var refused *signInHostError
	return refused, errors.As(err, &refused)
}

type requestKey struct{}

type requestFacts struct{ agent, host string }

func withRequestFacts(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), requestKey{}, requestFacts{agent: r.UserAgent(), host: r.Host}))
}

func factsOf(ctx context.Context) requestFacts {
	facts, _ := ctx.Value(requestKey{}).(requestFacts)
	return facts
}

func RequestHost(ctx context.Context) string { return factsOf(ctx).host }
