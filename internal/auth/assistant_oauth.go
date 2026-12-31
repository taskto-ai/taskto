package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

type assistantOAuth struct {
	s      *Service
	issuer string
	mu     sync.Mutex
	codes  map[string]assistantCode
}

type assistantCode struct {
	client, redirect, challenge string
	grant                       AssistantClient
	deadline                    time.Time
}

type registration struct {
	Name      string   `json:"client_name"`
	Redirects []string `json:"redirect_uris"`
	Auth      string   `json:"token_endpoint_auth_method"`
}

type AssistantConsent struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Redirect string `json:"redirect,omitempty"`
}

func (s *Service) AssistantIssuer() string {
	origin := strings.TrimSuffix(s.opts.PublicURL, "/")
	u, err := url.Parse(origin)
	if s.key == nil || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return origin
}

func (s *Service) AssistantRoutes(mux *http.ServeMux) {
	issuer := s.AssistantIssuer()
	if issuer == "" {
		return
	}
	o := &assistantOAuth{s: s, issuer: issuer, codes: map[string]assistantCode{}}
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"resource": issuer + "/mcp", "authorization_servers": []string{issuer}, "bearer_methods_supported": []string{"header"}, "scopes_supported": []string{"mcp"}})
	})
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/oauth/authorize", "token_endpoint": issuer + "/oauth/token", "registration_endpoint": issuer + "/oauth/register", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": []string{"mcp"}})
	})
	mux.HandleFunc("POST /oauth/register", o.register)
	mux.HandleFunc("POST /oauth/token", o.exchange)
	mux.Handle("POST /api/me/assistant-consent", s.RequireUser(o.consent(false)))
	mux.Handle("POST /api/workspaces/{workspace}/assistant-consent", s.RequireMember(o.consent(true)))
}

func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "#\\") || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	if u.Port() != "" {
		if _, err := strconv.ParseUint(u.Port(), 10, 16); err != nil {
			return false
		}
	}
	for _, part := range strings.Split(u.Hostname(), ".") {
		if !hostLabel.MatchString(part) {
			return false
		}
	}
	return len(u.Hostname()) <= 253 && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))
}

func (o *assistantOAuth) register(w http.ResponseWriter, r *http.Request) {
	var reg registration
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	if dec.Decode(&reg) != nil || !validName(strings.TrimSpace(reg.Name)) || len(reg.Redirects) < 1 || len(reg.Redirects) > 4 || reg.Auth != "" && reg.Auth != "none" {
		writeJSON(w, 400, map[string]string{"error": "invalid_client_metadata"})
		return
	}
	for _, uri := range reg.Redirects {
		if !validRedirect(uri) {
			writeJSON(w, 400, map[string]string{"error": "invalid_redirect_uri"})
			return
		}
	}
	reg.Auth = "none"
	raw, err := json.Marshal(reg)
	if err != nil {
		apierr.Internal(w)
		return
	}
	enc := base64.RawURLEncoding
	id := enc.EncodeToString(raw) + "." + enc.EncodeToString(o.s.key.MAC("assistant-registration", raw))
	writeJSON(w, 201, struct {
		registration
		ID        string   `json:"client_id"`
		Grants    []string `json:"grant_types"`
		Responses []string `json:"response_types"`
	}{reg, id, []string{"authorization_code"}, []string{"code"}})
}

func (o *assistantOAuth) validate(q url.Values) (registration, *url.URL, bool) {
	var reg registration
	data, sig, ok := strings.Cut(q.Get("client_id"), ".")
	raw, err := base64.RawURLEncoding.DecodeString(data)
	if !ok || err != nil || !hmac.Equal([]byte(sig), []byte(base64.RawURLEncoding.EncodeToString(o.s.key.MAC("assistant-registration", raw)))) ||
		json.Unmarshal(raw, &reg) != nil || !slices.Contains(reg.Redirects, q.Get("redirect_uri")) {
		return reg, nil, false
	}
	for _, v := range q {
		if len(v) != 1 {
			return reg, nil, false
		}
	}
	challenge, err := base64.RawURLEncoding.Strict().DecodeString(q.Get("code_challenge"))
	if err != nil || len(challenge) != sha256.Size || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" ||
		q.Get("scope") != "" && q.Get("scope") != "mcp" || q.Get("resource") != o.issuer+"/mcp" || len(q.Get("state")) > 1024 {
		return reg, nil, false
	}
	dest, err := url.Parse(q.Get("redirect_uri"))
	return reg, dest, err == nil
}

func (o *assistantOAuth) consent(decide bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string          `json:"query"`
			Allow *bool           `json:"allow"`
			Grant *AssistantGrant `json:"assistant"`
			Read  bool            `json:"read_conversations"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		q, err := url.ParseQuery(req.Query)
		reg, dest, ok := o.validate(q)
		if err != nil || !ok || decide && req.Allow == nil {
			apierr.Write(w, 400, apierr.CodeBadRequest, "invalid authorization request")
			return
		}
		host := strings.ToLower(dest.Hostname())
		out := AssistantConsent{Name: reg.Name, Host: host}
		if dest.Port() != "" {
			port, _ := strconv.ParseUint(dest.Port(), 10, 16)
			if (dest.Scheme != "https" || port != 443) && (dest.Scheme != "http" || port != 80) {
				out.Host += ":" + strconv.FormatUint(port, 10)
			}
		}
		if !decide {
			writeJSON(w, 200, out)
			return
		}
		response := url.Values{"iss": {o.issuer}}
		if q.Has("state") {
			response.Set("state", q.Get("state"))
		}
		if !*req.Allow {
			response.Set("error", "access_denied")
		} else {
			if req.Grant == nil {
				apierr.Write(w, 400, apierr.CodeBadRequest, "missing grant")
				return
			}
			req.Grant.Host = out.Host
			if !req.Grant.valid(w) {
				return
			}
			if !req.Grant.offeredOnConsent() {
				apierr.Write(w, 400, apierr.CodeBadRequest, "this permission can only be given in Settings")
				return
			}
			m, _ := MembershipFrom(r.Context())
			user, _ := UserFrom(r.Context())
			code, hash := newToken()
			expires := stamp(o.s.now().Add(30 * 24 * time.Hour))
			token, _, err := o.s.issueToken(r.Context(), o.s.sessionToken(r), m.WorkspaceID, user.ID, strings.TrimSpace(reg.Name), &expires, tokenScopes{readConversations: req.Read}, req.Grant, o.bearer(code))
			if err != nil {
				tokenCreationError(w, r, err)
				return
			}
			ticket := assistantCode{q.Get("client_id"), q.Get("redirect_uri"), q.Get("code_challenge"), AssistantClient{Accounts: o.s, User: user.ID, Token: token}, o.s.now().Add(time.Minute)}
			o.mu.Lock()
			o.codes[hash] = ticket
			o.mu.Unlock()
			time.AfterFunc(time.Minute, func() { o.mu.Lock(); delete(o.codes, hash); o.mu.Unlock() })
			response.Set("code", code)
		}
		dest.RawQuery = response.Encode()
		out.Redirect = dest.String()
		writeJSON(w, 200, out)
	})
}

func (o *assistantOAuth) bearer(code string) string {
	return AccessTokenPrefix + base64.RawURLEncoding.EncodeToString(o.s.key.MAC("assistant-oauth-token", []byte(code)))
}

var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

func (o *assistantOAuth) exchange(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	invalid := func() { writeJSON(w, 400, map[string]string{"error": "invalid_grant"}) }
	if r.ParseForm() != nil {
		invalid()
		return
	}
	q := r.PostForm
	for _, v := range q {
		if len(v) != 1 {
			invalid()
			return
		}
	}
	if q.Get("grant_type") != "authorization_code" || q.Get("resource") != o.issuer+"/mcp" || !verifierPattern.MatchString(q.Get("code_verifier")) {
		invalid()
		return
	}
	sum := sha256.Sum256([]byte(q.Get("code_verifier")))
	hash := hashToken(q.Get("code"))
	o.mu.Lock()
	ticket, ok := o.codes[hash]
	if ok && q.Get("client_id") == ticket.client && q.Get("redirect_uri") == ticket.redirect && hmac.Equal([]byte(ticket.challenge), []byte(base64.RawURLEncoding.EncodeToString(sum[:]))) {
		delete(o.codes, hash)
	} else {
		ok = false
	}
	o.mu.Unlock()
	if !ok || !o.s.now().Before(ticket.deadline) || ticket.grant.Check(r.Context(), nil) != nil {
		invalid()
		return
	}
	writeJSON(w, 200, map[string]any{"access_token": o.bearer(q.Get("code")), "token_type": "Bearer", "scope": "mcp", "expires_in": int64((30*24*time.Hour - time.Minute) / time.Second)})
}
