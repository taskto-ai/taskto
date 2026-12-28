//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/providers"
)

const (
	planWords   = "the launch is on the ninth of zanzibar"
	hangPlease  = "please wait"
	itModelList = `{"models":[
		{"type":"llm","key":"large","max_context_length":131072,"loaded_instances":[{"config":{"context_length":65536}}],"capabilities":{"trained_for_tool_use":true}},
		{"type":"llm","key":"small","max_context_length":8192,"loaded_instances":[{"config":{"context_length":8192}}],"capabilities":{"trained_for_tool_use":true}}]}`
)

type itOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *itOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *itOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

type itAPI struct {
	t    *testing.T
	base string
	http *http.Client
}

func (a *itAPI) send(method, path string, body any) (int, string) {
	a.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		a.t.Fatal(err)
	}
	var sent io.Reader
	if body != nil {
		sent = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(a.t.Context(), method, a.base+path, sent)
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := a.http.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

func (a *itAPI) want(status int, method, path string, body any) string {
	a.t.Helper()
	got, said := a.send(method, path, body)
	if got != status {
		a.t.Fatalf("%s %s: %d %s, want %d", method, path, got, said, status)
	}
	return said
}

func (a *itAPI) read(into any, status int, method, path string, body any) {
	a.t.Helper()
	if err := json.Unmarshal([]byte(a.want(status, method, path, body)), into); err != nil {
		a.t.Fatal(err)
	}
}

func startRealServer(t *testing.T) *itAPI {
	t.Helper()
	entry, err := filepath.Abs("../../agent/dist/test-entry.js")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "mi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin, own := filepath.Join(dir, "taskto"), filepath.Join(dir, "providers.json")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/taskto").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.WriteFile(own, []byte(`{"providers":[{"id":"script","kind":"script","name":"Script"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-addr", "127.0.0.1:0", "-data-dir", filepath.Join(dir, "data"), "-agent", "-agent-entry", entry, "-agent-providers", own, "-insecure-cookies", "-paired-computers"}
	if len(privcheck.Process{}.Problems(t.Context())) > 0 {
		args = append(args, "-"+privcheck.OverrideFlag)
	}
	server, output := exec.Command(bin, args...), &itOutput{}
	server.Stdout, server.Stderr = output, output
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = server.Process.Signal(os.Interrupt)
		ended := make(chan struct{})
		go func() { _ = server.Wait(); close(ended) }()
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			_ = server.Process.Kill()
			<-ended
		}
		if t.Failed() {
			t.Logf("the server said:\n%s", output)
		}
	})
	said := func(pattern string) string {
		var found []string
		eventuallyWithin(t, 60*time.Second, "the server to say "+pattern, func() bool {
			found = regexp.MustCompile(pattern).FindStringSubmatch(output.String())
			return found != nil
		})
		return found[1]
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &itAPI{t: t, base: "http://" + said(`taskto listening"? addr=(\S+)`), http: &http.Client{Jar: jar}}
	eventuallyWithin(t, 60*time.Second, "the agent runtime", func() bool {
		_, body := a.send("GET", "/healthz", nil)
		return strings.Contains(body, `"agent":"ready"`)
	})
	a.want(201, "POST", "/api/setup", map[string]string{"email": "owner@example.com", "name": "Owner", "password": testPassword, "workspace_name": "Home", "setup_token": said(`setup_token=([A-Za-z0-9_-]{43})`)})
	return a
}

type itProgram struct {
	*httptest.Server
	mu    sync.Mutex
	asked []string
	left  chan struct{}
}

func startItProgram(t *testing.T) *itProgram {
	t.Helper()
	p := &itProgram{left: make(chan struct{}, 4)}
	event := func(w io.Writer, delta, finish string) {
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":%s}]}\n\n", delta, finish)
	}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path == "GET /api/v1/models" {
			_, _ = io.WriteString(w, itModelList)
			return
		}
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.asked = append(p.asked, string(body))
		p.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		var asked struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			Tools []struct{} `json:"tools"`
		}
		_ = json.Unmarshal(body, &asked)
		last := asked.Messages[len(asked.Messages)-1].Role
		switch {
		case last == "user" && strings.Contains(string(body), hangPlease):
			event(w, `{"role":"assistant","content":"half an ans"}`, "null")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			p.left <- struct{}{}
			return
		case last == "user" && len(asked.Tools) > 0:
			event(w, `{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_doc","arguments":"{\"space_id\":1,\"path\":\"plan.md\"}"}}]}`, "null")
			event(w, `{}`, `"tool_calls"`)
		default:
			event(w, `{"role":"assistant","content":"answered at home"}`, "null")
			event(w, `{}`, `"stop"`)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *itProgram) calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

func pairTestComputer(t *testing.T, a *itAPI, p *itProgram) (node int64) {
	t.Helper()
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	ended := make(chan error, 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		ended <- serveUserMode(ctx, NodeOptions{
			CLI:     NewNodeCLIFactory(NodeCLIConfig{State: state.Path, WorkDir: filepath.Join(home, "work")}),
			Display: func() ([]string, error) { return nil, nil },
			Models:  NewNodeModelsFactory(state),
			Hold:    WorkSwitch(state),
		}, host)
	}()
	t.Cleanup(func() {
		stop()
		_ = waitUserEnd(t, ended)
	})
	var pairing NodePairing
	a.read(&pairing, 201, "POST", "/api/me/nodes/pairing", map[string]any{"password": testPassword})
	if err := pairUserOn(t.Context(), host, a.base, pairing.Code, "laptop", func(string) {}, redeemUserPairing); err != nil {
		t.Fatal(err)
	}
	var list NodeList
	a.read(&list, 200, "GET", "/api/me/nodes", nil)
	node = list.Nodes[0].ID
	a.want(204, "POST", fmt.Sprintf("/api/me/nodes/%d/confirm", node), map[string]any{"password": testPassword, "workspaces": []int{1}})
	model := fmt.Sprintf("/api/me/nodes/%d/model", node)
	eventuallyWithin(t, 30*time.Second, "the computer to say no address is set there", func() bool {
		_, body := a.send("GET", model, nil)
		return strings.Contains(body, `"computer":"off"`)
	})
	if status, body := a.send("PUT", model, map[string]string{"password": testPassword}); status != 409 || !strings.Contains(body, "node_model_off") {
		t.Fatalf("Settings alone turned it on: %d %s", status, body)
	}
	address := netip.MustParseAddrPort(strings.TrimPrefix(p.URL, "http://"))
	if err := SetNodeModel(state, nodemodels.Declared{Program: nodemodels.LMStudio, Address: address}); err != nil {
		t.Fatal(err)
	}
	a.want(204, "PUT", model, map[string]string{"password": testPassword})
	return node
}

func TestRealAgentAnswersWithAModelOfAPairedComputer(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	a, p := startRealServer(t), startItProgram(t)
	a.want(201, "PUT", "/api/workspaces/1/spaces/1/docs/plan.md", map[string]string{"content": "# Plan\n\n" + planWords})
	node := pairTestComputer(t, a, p)
	provider := providers.ComputerProvider(1, node)

	var models providers.ModelsReply
	a.read(&models, 200, "GET", "/api/workspaces/1/models", nil)
	var mine *providers.Choice
	for i, c := range models.Providers {
		if c.Provider == provider {
			mine = &models.Providers[i]
		}
	}
	if mine == nil || mine.State != providers.StateReady || len(mine.Models) != 2 || models.Default == nil || models.Default.Provider == provider {
		t.Fatalf("%+v", models)
	}

	open := func(model string) string {
		t.Helper()
		var c struct {
			ID int64 `json:"id"`
		}
		a.read(&c, 201, "POST", "/api/workspaces/1/conversations", map[string]any{"model": map[string]string{"provider": provider, "model_id": model}})
		return fmt.Sprintf("/api/workspaces/1/conversations/%d", c.ID)
	}
	says := func(chat, want string) string {
		t.Helper()
		var body string
		eventuallyWithin(t, 60*time.Second, "the chat to say "+want, func() bool {
			_, body = a.send("GET", chat+"/entries", nil)
			return strings.Contains(body, want)
		})
		return body
	}

	large := open("large")
	a.want(202, "POST", large+"/messages", map[string]string{"content": "when is the launch?"})
	says(large, "answered at home")
	calls := p.calls()
	if len(calls) < 2 || !strings.Contains(calls[0], `"read_doc"`) || strings.Contains(calls[0], planWords) || !strings.Contains(calls[1], planWords) {
		t.Fatalf("the program was asked %d times: %.4000s", len(calls), strings.Join(calls, "\n\n"))
	}

	small := open("small")
	before := len(p.calls())
	a.want(202, "POST", small+"/messages", map[string]string{"content": "when is the launch?"})
	says(small, "answered at home")
	if call := p.calls()[before]; strings.Contains(call, `"tools"`) || !strings.Contains(call, "You have no tools in this conversation") {
		t.Fatalf("a small context was given tools, or not told: %.3000s", call)
	}

	a.want(202, "POST", large+"/messages", map[string]string{"content": hangPlease})
	eventuallyWithin(t, 30*time.Second, "the reply in the computer's activity", func() bool {
		_, body := a.send("GET", fmt.Sprintf("/api/me/nodes/%d/activity", node), nil)
		return strings.Contains(body, `"kind":"model"`)
	})
	a.want(204, "DELETE", fmt.Sprintf("/api/me/nodes/%d", node), nil)
	select {
	case <-p.left:
	case <-time.After(20 * time.Second):
		t.Fatal("the program still answers after the computer was removed")
	}
	says(large, "computer_model_")
	before = len(p.calls())
	a.want(202, "POST", large+"/messages", map[string]string{"content": "and now?"})
	says(large, "computer_model_refused")
	if len(p.calls()) != before {
		t.Fatal("the program was asked after the computer was removed")
	}
}
