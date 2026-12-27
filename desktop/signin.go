package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	signInLimit     = 5 * time.Minute
	signInReadLimit = 5 * time.Second
	signInCloseWait = 2 * time.Second
	signInPort      = 1024
	signInPortTries = 20
	signInTokenSize = 32
)

var errSignInPort = errors.New("no port to wait on for the sign-in")

type browserSignIn struct {
	openPage   func(address string) error
	openWindow func(server, path string) error
	limit      time.Duration

	mu  sync.Mutex
	now *signInWait
}

type signInWait struct {
	server, host, state, verifier string

	http  *http.Server
	timer *time.Timer
}

func newToken() string {
	raw := make([]byte, signInTokenSize)
	_, _ = rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func isToken(text string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(text)
	return err == nil && len(raw) == signInTokenSize && len(text) == base64.RawURLEncoding.EncodedLen(signInTokenSize)
}

func (s *browserSignIn) begin(server string) error {
	listener, err := listenHere()
	if err != nil {
		return err
	}
	host := listener.Addr().String()
	wait := &signInWait{server: server, host: host, state: newToken(), verifier: newToken()}
	wait.http = &http.Server{Handler: s.answers(wait), ReadTimeout: signInReadLimit, WriteTimeout: signInReadLimit, ErrorLog: log.New(io.Discard, "", 0)}
	wait.http.SetKeepAlivesEnabled(false)
	s.mu.Lock()
	before := s.now
	s.now = wait
	wait.timer = time.AfterFunc(s.limit, func() { s.finish(wait) })
	s.mu.Unlock()
	before.stop()
	go func() { _ = wait.http.Serve(listener) }()
	if err := s.openPage(wait.page()); err != nil {
		s.finish(wait)
		return err
	}
	return nil
}

func listenHere() (net.Listener, error) {
	for range signInPortTries {
		listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		if at, ok := listener.Addr().(*net.TCPAddr); ok && at.Port >= signInPort {
			return listener, nil
		}
		_ = listener.Close()
	}
	return nil, errSignInPort
}

func (w *signInWait) page() string {
	challenge := sha256.Sum256([]byte(w.verifier))
	_, port, _ := net.SplitHostPort(w.host)
	return w.server + "/desktop/sign-in#challenge=" + base64.RawURLEncoding.EncodeToString(challenge[:]) + "&state=" + w.state + "&port=" + port
}

func (w *signInWait) stop() {
	if w == nil {
		return
	}
	w.timer.Stop()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), signInCloseWait)
		defer cancel()
		if w.http.Shutdown(ctx) != nil {
			_ = w.http.Close()
		}
	}()
}

func (s *browserSignIn) finish(wait *signInWait) bool {
	s.mu.Lock()
	running := wait != nil && s.now == wait
	if running {
		s.now = nil
	}
	s.mu.Unlock()
	if running {
		wait.stop()
	}
	return running
}

func (s *browserSignIn) end() {
	s.mu.Lock()
	wait := s.now
	s.mu.Unlock()
	s.finish(wait)
}

func (s *browserSignIn) keepOnly(server string) {
	s.mu.Lock()
	wait := s.now
	s.mu.Unlock()
	if wait != nil && wait.server != server {
		s.finish(wait)
	}
}

func (s *browserSignIn) answers(wait *signInWait) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		code, valid := wait.read(r)
		if !valid || !s.finish(wait) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Location", wait.server+"/desktop/done")
		w.WriteHeader(http.StatusSeeOther)
		if code != "" {
			go func() { _ = s.openWindow(wait.server, "/desktop/exchange#code="+code+"&verifier="+wait.verifier) }()
		}
	})
}

func (w *signInWait) read(r *http.Request) (code string, valid bool) {
	if r.Method != http.MethodGet || r.Host != w.host || r.URL.IsAbs() || r.URL.EscapedPath() != "/signin" {
		return "", false
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 2 || len(query["state"]) != 1 || subtle.ConstantTimeCompare([]byte(query["state"][0]), []byte(w.state)) != 1 {
		return "", false
	}
	if refused := query["error"]; len(refused) == 1 && refused[0] == "access_denied" {
		return "", true
	}
	if codes := query["code"]; len(codes) == 1 && isToken(codes[0]) {
		return codes[0], true
	}
	return "", false
}
