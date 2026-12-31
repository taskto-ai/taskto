package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/ownport"
)

const (
	filterUser      = "taskto"
	filterMaxConns  = 256
	filterMaxHeader = 16 << 10

	serverHeaderSlack = 4096
	filterIdle        = 2 * time.Minute
	filterDialWait    = 20 * time.Second
)

var filterPorts = []int{80, 443}

type FilterConfig struct {
	AllowLAN bool

	own      func() Own
	resolve  egress.Resolver
	policy   *egress.Policy
	ports    []int
	maxConns int
	idle     time.Duration
	refused  func(*url.URL)
}

type Filter struct {
	secret  string
	want    []byte
	ports   []int
	idle    time.Duration
	refused func(*url.URL)
	own     func() Own
	dialer  *egress.Dialer
	tr      *http.Transport
	ln      net.Listener
	srv     *http.Server

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	done   chan struct{}
	wg     sync.WaitGroup
}

func StartFilter(cfg FilterConfig) (*Filter, error) {
	policy := egress.MustParse("public")
	switch {
	case cfg.policy != nil:
		policy = *cfg.policy
	case cfg.AllowLAN:
		policy = egress.Any
	}
	f := &Filter{
		ports:   cfg.ports,
		idle:    cfg.idle,
		refused: cfg.refused,
		own:     cfg.own,
		conns:   map[net.Conn]struct{}{},
		done:    make(chan struct{}),
	}
	if f.ports == nil {
		f.ports = filterPorts
	}
	if f.idle <= 0 {
		f.idle = filterIdle
	}
	maxConns := cfg.maxConns
	if maxConns <= 0 {
		maxConns = filterMaxConns
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	f.secret = base64.RawURLEncoding.EncodeToString(raw)
	f.want = []byte("Basic " + base64.StdEncoding.EncodeToString([]byte(filterUser+":"+f.secret)))
	f.dialer = &egress.Dialer{Policy: policy, Resolve: cfg.resolve, Timeout: filterDialWait}
	f.tr = &http.Transport{
		Proxy:                 nil,
		DialContext:           f.dialer.DialContext,
		DisableCompression:    true,
		MaxIdleConns:          32,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	ln, err := ownport.Listen(context.Background())
	if err != nil {
		return nil, err
	}
	f.ln = &limitListener{Listener: ln, sem: make(chan struct{}, maxConns), done: f.done}
	f.srv = &http.Server{
		Handler:           f,
		MaxHeaderBytes:    filterMaxHeader - serverHeaderSlack,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       f.idle,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
	}
	f.srv.SetKeepAlivesEnabled(false)
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		_ = f.srv.Serve(f.ln)
	}()
	return f, nil
}

func (f *Filter) Addr() string { return f.ln.Addr().String() }

func (f *Filter) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		f.wg.Wait()
		return nil
	}
	f.closed = true
	close(f.done)
	open := make([]net.Conn, 0, len(f.conns))
	for c := range f.conns {
		open = append(open, c)
	}
	f.mu.Unlock()
	err := f.srv.Close()
	for _, c := range open {
		_ = c.Close()
	}
	f.tr.CloseIdleConnections()
	f.wg.Wait()
	return err
}

func (f *Filter) track(conns ...net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	for _, c := range conns {
		f.conns[c] = struct{}{}
	}
	f.wg.Add(1)
	return true
}

func (f *Filter) untrack(conns ...net.Conn) {
	f.mu.Lock()
	for _, c := range conns {
		delete(f.conns, c)
	}
	f.mu.Unlock()
	f.wg.Done()
}

func (f *Filter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), f.want) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="taskto"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		f.tunnel(w, r)
		return
	}
	f.forward(w, r)
}

func (f *Filter) allowedPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && slices.Contains(f.ports, n)
}

func (f *Filter) isOwn(host, port string) bool {
	return f.own != nil && f.own().Covers(host, port)
}

func (f *Filter) fail(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, egress.ErrRefused) {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if f.refused != nil {
		f.refused(r.URL)
	}
	w.WriteHeader(http.StatusForbidden)
}

func (f *Filter) tunnel(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || host == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !f.allowedPort(port) || f.isOwn(host, port) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	up, err := f.dialer.DialContext(r.Context(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		f.fail(w, r, err)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	client, buffered, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	if !f.track(client, up) {
		_ = client.Close()
		_ = up.Close()
		return
	}
	defer f.untrack(client, up)
	end := func() {
		_ = client.Close()
		_ = up.Close()
	}
	defer end()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	touch := func() {
		deadline := time.Now().Add(f.idle)
		_ = client.SetDeadline(deadline)
		_ = up.SetDeadline(deadline)
	}
	touch()
	var pipes sync.WaitGroup
	pipes.Add(2)
	go func() { defer pipes.Done(); pipe(up, buffered.Reader, touch); end() }()
	go func() { defer pipes.Done(); pipe(client, up, touch); end() }()
	pipes.Wait()
}

func pipe(dst io.Writer, src io.Reader, touch func()) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			touch()
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

var hopByHop = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func stripHopByHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for name := range strings.SplitSeq(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopByHop {
		h.Del(name)
	}
}

func (f *Filter) forward(w http.ResponseWriter, r *http.Request) {
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Host == f.Addr() {
		w.WriteHeader(http.StatusOK)
		return
	}
	port := "80"
	if _, p, err := net.SplitHostPort(r.URL.Host); err == nil {
		port = p
	}
	if !f.allowedPort(port) || f.isOwn(r.URL.Hostname(), port) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.EnableFullDuplex()
	abandon := func() {
		if c, ok := r.Context().Value(connKey{}).(*limitConn); ok {
			c.abandon()
		}
	}
	defer abandon()
	stalled := time.AfterFunc(f.idle, func() {
		cancel()
		abandon()
	})
	defer stalled.Stop()
	progress := func() { stalled.Reset(f.idle) }
	out := r.Clone(ctx)
	if r.Body != http.NoBody {
		out.Body = &progressBody{ReadCloser: r.Body, progress: progress}
	}
	out.RequestURI = ""
	out.URL = &url.URL{Scheme: "http", Host: r.URL.Host, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: r.URL.RawQuery}
	stripHopByHop(out.Header)
	resp, err := f.tr.RoundTrip(out)
	if err != nil {
		f.fail(w, r, err)
		return
	}
	defer resp.Body.Close()
	stripHopByHop(resp.Header)
	for name, values := range resp.Header {
		w.Header()[name] = values
	}
	w.WriteHeader(resp.StatusCode)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			progress()
			_ = rc.SetWriteDeadline(time.Now().Add(f.idle))
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if errors.Is(err, io.EOF) {
			_ = rc.SetWriteDeadline(time.Now().Add(f.idle))
			return
		}
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

type progressBody struct {
	io.ReadCloser
	progress func()
}

func (b *progressBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.progress()
	}
	return n, err
}

type limitListener struct {
	net.Listener
	sem  chan struct{}
	done <-chan struct{}
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitConn{Conn: c, release: sync.OnceFunc(func() { <-l.sem })}, nil
}

type connKey struct{}

type limitConn struct {
	net.Conn
	release func()
	dead    atomic.Bool
}

func (c *limitConn) abandon() {
	c.dead.Store(true)
	_ = c.Conn.SetReadDeadline(time.Unix(1, 0))
}

func (c *limitConn) SetReadDeadline(t time.Time) error {
	if c.dead.Load() {
		t = time.Unix(1, 0)
	}
	return c.Conn.SetReadDeadline(t)
}

func (c *limitConn) Close() error {
	err := c.Conn.Close()
	c.release()
	return err
}
