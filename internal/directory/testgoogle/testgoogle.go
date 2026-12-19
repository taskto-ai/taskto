package testgoogle

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	ClientID     = "123456789012-fakefakefakefake.apps.googleusercontent.com"
	ClientSecret = "fake-client-secret-0001"
	RefreshToken = "fake-refresh-token-0001"
	AuthCode     = "fake-authorization-code-0001"

	ScopeUsersReadonly = "https://www.googleapis.com/auth/admin.directory.user.readonly"
	ScopeUsersWrite    = "https://www.googleapis.com/auth/admin.directory.user"

	accessToken = "fake-access-token-0001"
)

type User struct {
	ID        string
	Email     string
	Name      string
	Suspended bool
	Archived  bool
	Deleted   bool
	Hidden    bool
}

type Request struct {
	Method string
	Path   string
	Query  url.Values
}

type Server struct {
	srv *httptest.Server

	mu       sync.Mutex
	users    []User
	page     int
	scope    string
	revoked  bool
	status   int
	delay    time.Duration
	requests []Request
	exchange []url.Values
	gone     []string
	revoke   int
	onGone   func()
}

func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{page: 500, scope: ScopeUsersReadonly + " openid email"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", s.token)
	mux.HandleFunc("POST /revoke", s.revokeToken)
	mux.HandleFunc("GET /admin/directory/v1/users", s.list)
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *Server) TokenURL() string { return s.srv.URL + "/token" }

func (s *Server) RevokeURL() string { return s.srv.URL + "/revoke" }

func (s *Server) APIBase() string { return s.srv.URL }

func (s *Server) Add(u User) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users = append(s.users, u)
}

func (s *Server) Update(id string, change func(*User)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == id {
			change(&s.users[i])
		}
	}
}

func (s *Server) Suspend(id string) { s.Update(id, func(u *User) { u.Suspended = true }) }
func (s *Server) Restore(id string) {
	s.Update(id, func(u *User) { u.Suspended, u.Archived = false, false })
}
func (s *Server) Delete(id string) { s.Update(id, func(u *User) { u.Deleted = true }) }
func (s *Server) Hide(id string)   { s.Update(id, func(u *User) { u.Hidden = true }) }

func (s *Server) PageSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.page = n
}

func (s *Server) GrantScopes(scopes string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scope = scopes
}

func (s *Server) RevokeConsent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = true
}

func (s *Server) FailDirectory(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

func (s *Server) FailRevoke(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoke = status
}

func (s *Server) RevokedTokens() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.gone)
}

func (s *Server) Delay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay = d
}

func (s *Server) OnDeletedListing(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onGone = f
}

func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *Server) Exchanges() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.exchange)
}

func (s *Server) DirectoryReads() int {
	n := 0
	for _, r := range s.Requests() {
		if r.Path == "/admin/directory/v1/users" {
			n++
		}
	}
	return n
}

func (s *Server) record(r *http.Request) {
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	grant := r.PostForm.Get("grant_type")
	switch {
	case r.PostForm.Get("client_id") != ClientID || r.PostForm.Get("client_secret") != ClientSecret || (grant != "refresh_token" && grant != "authorization_code"):
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
	case grant == "authorization_code":
		s.exchange = append(s.exchange, r.PostForm)
		if r.PostForm.Get("code") != AuthCode || r.PostForm.Get("code_verifier") == "" || r.PostForm.Get("redirect_uri") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": accessToken, "refresh_token": RefreshToken, "expires_in": 3599, "token_type": "Bearer", "scope": s.scope})
	case s.revoked || r.PostForm.Get("refresh_token") != RefreshToken:
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": accessToken, "expires_in": 3599, "token_type": "Bearer", "scope": s.scope})
	}
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r)
	if err := r.ParseForm(); err != nil || r.PostForm.Get("token") == "" || r.URL.RawQuery != "" {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if s.revoke != 0 {
		w.WriteHeader(s.revoke)
		return
	}
	s.gone = append(s.gone, r.PostForm.Get("token"))
}

type name struct {
	FullName string `json:"fullName"`
}

type user struct {
	ID           string `json:"id"`
	PrimaryEmail string `json:"primaryEmail"`
	Suspended    bool   `json:"suspended"`
	Archived     bool   `json:"archived"`
	Name         name   `json:"name"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	delay, onGone := s.delay, s.onGone
	s.mu.Unlock()
	time.Sleep(delay)
	if onGone != nil && r.URL.Query().Get("showDeleted") == "true" {
		onGone()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r)
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+accessToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	q := r.URL.Query()
	showDeleted := q.Get("showDeleted")
	if q.Get("customer") != "my_customer" || (showDeleted != "false" && showDeleted != "true") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var live []user
	for _, u := range s.users {
		if !u.Hidden && u.Deleted == (showDeleted == "true") {
			live = append(live, user{ID: u.ID, PrimaryEmail: u.Email, Suspended: u.Suspended, Archived: u.Archived, Name: name{FullName: u.Name}})
		}
	}
	size := s.page
	if asked, err := strconv.Atoi(q.Get("maxResults")); err == nil && asked > 0 && asked < size {
		size = asked
	}
	start := 0
	if token := q.Get("pageToken"); token != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(token, "page-"))
		if err != nil || n < 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		start = n
	}
	end := min(start+size, len(live))
	reply := map[string]any{"users": live[min(start, end):end]}
	if end < len(live) {
		reply["nextPageToken"] = "page-" + strconv.Itoa(end)
	}
	_ = json.NewEncoder(w).Encode(reply)
}
