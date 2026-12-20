package scim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/suspension"
)

const (
	ContentType = "application/scim+json"
	ErrorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"

	MaxBody          = 1 << 20
	clientAttempts   = 600
	workspaceHits    = 1200
	limitWindow      = time.Minute
	requestReadLimit = 30 * time.Second
)

type Options struct {
	Now       func() time.Time
	Directory Directory
	Groups    Groups
}

type Service struct {
	tokens    *Store
	directory Directory
	groups    Groups
	perClient *ratelimit.Limiter
	perSpace  *ratelimit.Limiter
}

func New(tokens *Store, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	tokens.now = now
	return &Service{
		tokens:    tokens,
		directory: opts.Directory,
		groups:    opts.Groups,
		perClient: ratelimit.New(clientAttempts, limitWindow, now),
		perSpace:  ratelimit.New(workspaceHits, limitWindow, now),
	}
}

type workspaceKey struct{}

func WorkspaceFrom(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(workspaceKey{}).(int64)
	return id, ok
}

type errorBody struct {
	Schemas []string `json:"schemas"`
	Status  string   `json:"status"`
	Type    string   `json:"scimType,omitempty"`
	Detail  string   `json:"detail"`
}

func WriteError(w http.ResponseWriter, status int, code apierr.Code) {
	writeTyped(w, status, code, "")
}

func writeTyped(w http.ResponseWriter, status int, code apierr.Code, scimType string) {
	w.Header().Set("Content-Type", ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorBody{Schemas: []string{ErrorSchema}, Status: strconv.Itoa(status), Type: scimType, Detail: string(code)})
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int((wait+time.Second-1)/time.Second))))
	WriteError(w, http.StatusTooManyRequests, apierr.CodeSCIMRateLimited)
}

func tokenRequired(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
	WriteError(w, http.StatusUnauthorized, apierr.CodeSCIMTokenRequired)
}

func clientKey(r *http.Request) string {
	host := audit.ClientFrom(r.Context())
	if host == "" {
		var err error
		if host, _, err = net.SplitHostPort(r.RemoteAddr); err != nil {
			host = r.RemoteAddr
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.WithZone("").Unmap()
		if addr.Is6() {
			prefix, _ := addr.Prefix(64)
			return prefix.String()
		}
		return addr.String()
	}
	return host
}

func bearer(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	scheme, value, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	value = strings.TrimSpace(value)
	return value, strings.HasPrefix(value, TokenPrefix)
}

func boundBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > MaxBody {
		WriteError(w, http.StatusRequestEntityTooLarge, apierr.CodeSCIMTooLarge)
		return false
	}
	if r.ContentLength >= 0 || r.Body == nil || r.Body == http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, MaxBody)
		return true
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	switch {
	case err != nil:
		WriteError(w, http.StatusBadRequest, apierr.CodeBadRequest)
		return false
	case len(raw) > MaxBody:
		WriteError(w, http.StatusRequestEntityTooLarge, apierr.CodeSCIMTooLarge)
		return false
	}
	r.Body = http.MaxBytesReader(w, io.NopCloser(bytes.NewReader(raw)), MaxBody)
	r.ContentLength = int64(len(raw))
	return true
}

func (s *Service) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(requestReadLimit))
		if ok, wait := s.perClient.Take(clientKey(r)); !ok {
			tooMany(w, wait)
			return
		}
		if !boundBody(w, r) {
			return
		}
		presented, ok := bearer(r)
		if !ok {
			tokenRequired(w)
			return
		}
		workspace, err := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
		if err != nil || workspace <= 0 {
			tokenRequired(w)
			return
		}
		switch err := s.tokens.Verify(r.Context(), workspace, presented); {
		case errors.Is(err, ErrNotEnabled), errors.Is(err, ErrTokenMismatch):
			tokenRequired(w)
			return
		case err != nil:
			if r.Context().Err() == nil {
				slog.ErrorContext(r.Context(), "scim: checking the token", "err", err)
			}
			WriteError(w, http.StatusInternalServerError, apierr.CodeInternal)
			return
		}
		if suspended, err := suspension.Is(r.Context(), s.tokens.db, workspace); err != nil {
			if r.Context().Err() == nil {
				slog.ErrorContext(r.Context(), "scim: checking the workspace", "err", err)
			}
			WriteError(w, http.StatusInternalServerError, apierr.CodeInternal)
			return
		} else if suspended {
			WriteError(w, http.StatusForbidden, apierr.CodeWorkspaceSuspended)
			return
		}
		if ok, wait := s.perSpace.Take(strconv.FormatInt(workspace, 10)); !ok {
			tooMany(w, wait)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), workspaceKey{}, workspace)))
	})
}
