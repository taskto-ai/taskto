package nodes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

const (
	toolRelayPath          = "/mcp"
	toolRelayPerExecution  = 4
	toolRelayInFlight      = 8
	toolRelayHeaderBytes   = 8 << 10
	toolRelayHeaderTimeout = 10 * time.Second
	toolRelayIdleTimeout   = 30 * time.Second
)

var toolRelayReadTimeout = 30 * time.Second

var (
	ErrToolRelayClosed  = errors.New("the tools relay is closed")
	ErrToolRelayTaken   = errors.New("this execution already has a tools relay registration")
	ErrToolRelayInvalid = errors.New("the tools relay registration is not valid")
	ErrToolRelayNoGate  = errors.New("the tools relay has no gate to send through yet")
)

type MCPPoster interface {
	PostMCP(ctx context.Context, token, approval string, message []byte) (RelayReply, error)
}

type toolRegistration struct {
	execution string
	server    string
	ctx       context.Context
	cancel    context.CancelFunc
	inFlight  int
}

type ToolRelay struct {
	listener net.Listener
	server   *http.Server
	host     string
	poster   atomic.Pointer[MCPPoster]

	mu     sync.Mutex
	closed bool
	byHash map[[sha256.Size]byte]*toolRegistration
	byExec map[string]*toolRegistration
	total  int
}

func NewToolRelay() (*ToolRelay, error) {
	listener, err := new(net.ListenConfig).Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &ToolRelay{
		listener: listener,
		host:     listener.Addr().String(),
		byHash:   map[[sha256.Size]byte]*toolRegistration{},
		byExec:   map[string]*toolRegistration{},
	}
	r.server = &http.Server{
		Handler:           http.HandlerFunc(r.serve),
		MaxHeaderBytes:    toolRelayHeaderBytes,
		ReadHeaderTimeout: toolRelayHeaderTimeout,
		ReadTimeout:       toolRelayReadTimeout,
		IdleTimeout:       toolRelayIdleTimeout,
	}
	go func() { _ = r.server.Serve(listener) }()
	return r, nil
}

func (r *ToolRelay) Use(p MCPPoster) { r.poster.Store(&p) }

func (r *ToolRelay) URL() string { return "http://" + r.host + toolRelayPath }

func (r *ToolRelay) Register(execution, serverToken string) (cliworker.Tools, func(), error) {
	if execution == "" || !validRelayToken(serverToken) {
		return cliworker.Tools{}, nil, ErrToolRelayInvalid
	}
	if r.poster.Load() == nil {
		return cliworker.Tools{}, nil, ErrToolRelayNoGate
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return cliworker.Tools{}, nil, err
	}
	local := hex.EncodeToString(raw)
	ctx, cancel := context.WithCancel(context.Background())
	reg := &toolRegistration{execution: execution, server: serverToken, ctx: ctx, cancel: cancel}
	hash := sha256.Sum256([]byte(local))
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		cancel()
		return cliworker.Tools{}, nil, ErrToolRelayClosed
	}
	if _, taken := r.byExec[execution]; taken {
		cancel()
		return cliworker.Tools{}, nil, ErrToolRelayTaken
	}
	r.byHash[hash] = reg
	r.byExec[execution] = reg
	return cliworker.Tools{URL: r.URL(), Token: local}, func() { r.release(hash, reg) }, nil
}

func (r *ToolRelay) release(hash [sha256.Size]byte, reg *toolRegistration) {
	r.mu.Lock()
	if r.byHash[hash] == reg {
		delete(r.byHash, hash)
		delete(r.byExec, reg.execution)
	}
	r.mu.Unlock()
	reg.cancel()
}

func (r *ToolRelay) Close() error {
	r.mu.Lock()
	r.closed = true
	regs := make([]*toolRegistration, 0, len(r.byExec))
	for _, reg := range r.byExec {
		regs = append(regs, reg)
	}
	r.byHash = map[[sha256.Size]byte]*toolRegistration{}
	r.byExec = map[string]*toolRegistration{}
	r.mu.Unlock()
	for _, reg := range regs {
		reg.cancel()
	}
	return r.server.Close()
}

func (r *ToolRelay) take(token string) (*toolRegistration, int) {
	hash := sha256.Sum256([]byte(token))
	r.mu.Lock()
	defer r.mu.Unlock()
	reg := r.byHash[hash]
	switch {
	case reg == nil:
		return nil, http.StatusUnauthorized
	case reg.inFlight >= toolRelayPerExecution || r.total >= toolRelayInFlight:
		return nil, http.StatusTooManyRequests
	}
	reg.inFlight++
	r.total++
	return reg, 0
}

func (r *ToolRelay) give(reg *toolRegistration) {
	r.mu.Lock()
	reg.inFlight--
	r.total--
	r.mu.Unlock()
}

func bearer(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || !validRelayToken(token) {
		return "", false
	}
	return token, true
}

func relayText(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text)
}

func (r *ToolRelay) serve(w http.ResponseWriter, req *http.Request) {
	switch {
	case req.URL.EscapedPath() != toolRelayPath || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Opaque != "":
		relayText(w, http.StatusNotFound, "not found")
		return
	case req.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		relayText(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	case req.Host != r.host || len(req.Header.Values("Origin")) != 0:
		relayText(w, http.StatusForbidden, "refused")
		return
	}
	token, ok := bearer(req)
	if !ok {
		relayText(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	reg, status := r.take(token)
	switch {
	case status == http.StatusUnauthorized:
		relayText(w, status, "unauthorized")
		return
	case reg == nil:
		relayText(w, status, "too many requests")
		return
	}
	defer r.give(reg)
	types := req.Header.Values("Content-Type")
	if len(types) != 1 {
		relayText(w, http.StatusUnsupportedMediaType, "unsupported media type")
		return
	}
	if kind, _, err := mime.ParseMediaType(types[0]); err != nil || kind != "application/json" {
		relayText(w, http.StatusUnsupportedMediaType, "unsupported media type")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, requestBodyLimit))
	if err != nil {
		relayText(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	p := r.poster.Load()
	if p == nil {
		relayText(w, http.StatusServiceUnavailable, "the gate is not ready")
		return
	}
	if reg.ctx.Err() != nil {
		relayText(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	base, cancel := context.WithCancel(req.Context())
	defer cancel()
	stop := context.AfterFunc(reg.ctx, cancel)
	defer stop()
	reply, err := (*p).PostMCP(registrationContext{Context: base, reg: reg}, reg.server, "", body)
	switch {
	case errors.Is(err, ErrRelayArgument):
		relayText(w, http.StatusBadRequest, "this message is not accepted")
		return
	case errors.Is(err, ErrRequestTooLarge):
		relayText(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	case errors.Is(err, ErrRequestBusy), errors.Is(err, ErrTooManyRequests):
		relayText(w, http.StatusServiceUnavailable, "the gate is busy and the call was not made")
		return
	case err != nil || reg.ctx.Err() != nil:
		relayText(w, http.StatusBadGateway, "the outcome of this call is unknown")
		return
	}
	status = reply.Status
	if status == http.StatusConflict && approvalRefusal(reply.Body) {
		status = http.StatusOK
	}
	w.Header().Set("Cache-Control", "no-store")
	if len(reply.Body) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(reply.Body)
}

type registrationContext struct {
	context.Context
	reg *toolRegistration
}

func (c registrationContext) Err() error {
	if err := c.reg.ctx.Err(); err != nil {
		return err
	}
	return c.Context.Err()
}

func approvalRefusal(body []byte) bool {
	var m struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(body, &m) != nil || m.Version != "2.0" || len(m.ID) == 0 || string(m.ID) == "null" || !m.Result.IsError || len(m.Result.Content) != 1 {
		return false
	}
	return strings.Contains(m.Result.Content[0].Text, string(apierr.CodeNodeToolApproval))
}
