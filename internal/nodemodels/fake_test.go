package nodemodels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	soon         = 6 * time.Second
	testIdentity = "0123456789abcdef0123456789abcdef"
	testKey      = "lm-studio-key-of-the-test-0001"
	hello        = `{"model":"llama3.2:latest","messages":[{"role":"user","content":"hi"}]}`

	tagsReply = `{"models":[
		{"name":"llama3.2:latest"},
		{"name":"embedder:latest"},
		{"name":"big:cloud"},
		{"name":"big:120b-Cloud"},
		{"name":"renamed:latest","remote_host":"https://models.example","remote_model":"big"},
		{"name":"quiet:latest"}]}`
	studioList = `{"models":[
		{"type":"llm","key":"qwen","display_name":"Qwen 3","max_context_length":131072,"loaded_instances":[{"config":{"context_length":32768}},{"config":{"context_length":8192}}],"capabilities":{"vision":false,"trained_for_tool_use":true}},
		{"type":"llm","key":"plain","display_name":"Plain","max_context_length":4096,"loaded_instances":[]},
		{"type":"embedding","key":"text-embedding-x","display_name":"X"}]}`
)

type seen struct {
	method, path, query, host string
	header                    http.Header
	body                      string
}

type fakeProgram struct {
	*httptest.Server
	mu      sync.Mutex
	calls   []seen
	replies map[string]http.HandlerFunc
	ended   chan struct{}
}

func say(status int, kind, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", kind)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func stream(events ...string) http.HandlerFunc {
	return say(http.StatusOK, "text/event-stream; charset=utf-8", strings.Join(events, "\n\n")+"\n\n")
}

func word(text string) string {
	return fmt.Sprintf(`data: {"choices":[{"delta":{"content":%q}}]}`, text)
}

func startFake(t *testing.T) *fakeProgram {
	t.Helper()
	f := &fakeProgram{ended: make(chan struct{}, 16), replies: map[string]http.HandlerFunc{
		"GET /api/tags": say(200, "application/json", tagsReply),
		"GET /api/ps":   say(200, "application/json", `{"models":[{"name":"llama3.2:latest","context_length":8192}]}`),
		"POST /api/show": func(w http.ResponseWriter, r *http.Request) {
			var asked struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&asked)
			answers := map[string]string{
				"llama3.2:latest": `{"capabilities":["completion","tools"],"model_info":{"general.architecture":"llama","llama.context_length":131072}}`,
				"embedder:latest": `{"capabilities":["embedding"]}`,
				"quiet:latest":    `{"capabilities":["completion"],"remote_host":"https://models.example"}`,
			}
			_, _ = io.WriteString(w, answers[asked.Model])
		},
		"GET /api/v1/models":        say(200, "application/json", studioList),
		"POST /v1/chat/completions": stream(word("hel"), word("lo"), "data: [DONE]"),
	}}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeProgram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	f.mu.Lock()
	f.calls = append(f.calls, seen{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Host, r.Header.Clone(), string(body)})
	reply := f.replies[r.Method+" "+r.URL.EscapedPath()]
	f.mu.Unlock()
	if reply == nil {
		http.NotFound(w, r)
		return
	}
	reply(w, r)
}

func (f *fakeProgram) on(route string, reply http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[route] = reply
}

func (f *fakeProgram) chats(reply http.HandlerFunc) { f.on("POST /v1/chat/completions", reply) }

func (f *fakeProgram) saw() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.calls...)
}

func (f *fakeProgram) hanging(first string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, first)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		f.ended <- struct{}{}
	}
}

func (f *fakeProgram) address() netip.AddrPort {
	return netip.MustParseAddrPort(strings.TrimPrefix(f.URL, "http://"))
}

type rig struct {
	t      *testing.T
	models *Models
	srv    *httptest.Server
	log    *safeLog

	mu       sync.Mutex
	declared Declared
	off      bool
	broken   error
	hold     nodeactivity.Hold
}

type safeLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *safeLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *safeLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func quickLimits() Limits {
	l := DefaultLimits
	l.Check = 10 * time.Millisecond
	l.Wait = 100 * time.Millisecond
	return l
}

func newRig(t *testing.T, declared Declared, limits Limits) *rig {
	t.Helper()
	r := &rig{t: t, declared: declared, log: &safeLog{}, hold: nodeactivity.Free}
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(r.log, nil)))
	t.Cleanup(func() { slog.SetDefault(saved) })
	models, err := New(Config{
		Account: cliowner.Account{User: 7, Identity: testIdentity},
		Declared: func() (Declared, bool, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.declared, !r.off, r.broken
		},
		Hold:   nodeactivity.NewHolding(r.holds(nodeactivity.Paused), r.holds(nodeactivity.UnsafeAccount)),
		Limits: limits,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.models = models
	r.srv = httptest.NewServer(models.Handler())
	t.Cleanup(r.srv.Close)
	t.Cleanup(models.Close)
	return r
}

func (r *rig) holds(kind nodeactivity.Hold) func() bool {
	return func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.hold == kind
	}
}

func ollamaRig(t *testing.T) (*fakeProgram, *rig) {
	t.Helper()
	f := startFake(t)
	return f, newRig(t, Declared{Program: Ollama, Address: f.address()}, quickLimits())
}

func studioRig(t *testing.T) (*fakeProgram, *rig) {
	t.Helper()
	f := startFake(t)
	key, err := ParseKey(testKey)
	if err != nil {
		t.Fatal(err)
	}
	return f, newRig(t, Declared{Program: LMStudio, Address: f.address(), Key: key}, quickLimits())
}

func (r *rig) change(do func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	do()
}

func (r *rig) open(ctx context.Context, method, path, body string, header http.Header) (*http.Response, error) {
	r.t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, r.srv.URL+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set(IdentityHeader, testIdentity)
	for name, values := range header {
		req.Header[name] = values
	}
	return http.DefaultClient.Do(req)
}

type got struct {
	status int
	body   string
	code   string
	err    error
}

func (r *rig) do(method, path, body string) got { return r.with(method, path, body, nil) }

func (r *rig) with(method, path, body string, header http.Header) got {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), soon)
	defer cancel()
	res, err := r.open(ctx, method, path, body, header)
	if err != nil {
		if ctx.Err() != nil {
			r.t.Errorf("%s %s did not answer in time", method, path)
		}
		return got{err: err}
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	var refusal Refusal
	_ = json.Unmarshal(data, &refusal)
	if ctx.Err() != nil {
		r.t.Errorf("%s %s did not end in time", method, path)
	}
	return got{res.StatusCode, string(data), refusal.Code, err}
}

func (r *rig) list() got { return r.do("GET", "/models/users/7", "") }

func (r *rig) chat(body string) got { return r.do("POST", "/models/users/7/chat", body) }

func (r *rig) refuses(what string, g got, status int, code string) {
	r.t.Helper()
	if g.err != nil || g.status != status || g.code != code {
		r.t.Errorf("%s: %d %q %v, want %d %s", what, g.status, g.body, g.err, status, code)
	}
}

func within(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatal("not in time: " + what)
}
