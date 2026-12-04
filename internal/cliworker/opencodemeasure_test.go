//go:build unix

package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker/opencodeacp"
)

type scriptedCall struct {
	Name string
	Args map[string]any
}

type scriptedModel struct {
	URL   string
	mu    sync.Mutex
	tools map[string]bool
	asked []string
}

func (m *scriptedModel) requests() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.asked...)
}

func (m *scriptedModel) toolNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for n := range m.tools {
		names = append(names, n)
	}
	return names
}

func newScriptedModel(t *testing.T, script func(prompt string) []scriptedCall) *scriptedModel {
	t.Helper()
	m := &scriptedModel{tools: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []struct {
				Function struct {
					Name        string          `json:"name"`
					Description string          `json:"description"`
					Parameters  json.RawMessage `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		m.mu.Lock()
		for _, tool := range req.Tools {
			m.tools[tool.Function.Name] = true
			if dir := os.Getenv("TASKTO_OPENCODE_LOG_DIR"); dir != "" {
				_ = os.WriteFile(filepath.Join(dir, "schema-"+tool.Function.Name+".json"), tool.Function.Parameters, 0o600)
				_ = os.WriteFile(filepath.Join(dir, "desc-"+tool.Function.Name+".txt"), []byte(tool.Function.Description), 0o600)
			}
		}
		m.mu.Unlock()
		step, prompt := 0, ""
		for i := len(req.Messages) - 1; i >= 0; i-- {
			if req.Messages[i].Role == "user" {
				prompt = string(req.Messages[i].Content)
				break
			}
			if req.Messages[i].Role == "tool" {
				step++
			}
		}
		m.mu.Lock()
		m.asked = append(m.asked, fmt.Sprintf("step=%d tools=%d prompt=%.80q", step, len(req.Tools), prompt))
		m.mu.Unlock()
		calls := script(prompt)
		delta, finish := map[string]any{"role": "assistant", "content": "Done."}, "stop"
		if step < len(calls) {
			args, _ := json.Marshal(calls[step].Args)
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"index": 0, "id": fmt.Sprintf("scripted-%d", step), "type": "function",
				"function": map[string]any{"name": calls[step].Name, "arguments": string(args)},
			}}}
			finish = "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, part := range []map[string]any{{"delta": delta, "finish_reason": nil}, {"delta": map[string]any{}, "finish_reason": finish}} {
			part["index"] = 0
			b, _ := json.Marshal(map[string]any{"id": "scripted", "object": "chat.completion.chunk", "created": 1, "model": "fixture", "choices": []any{part}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	m.URL = srv.URL + "/v1"
	return m
}

type hitCounter struct {
	mu   sync.Mutex
	hits []string
}

func (h *hitCounter) add(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hits = append(h.hits, s)
}

func (h *hitCounter) list() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.hits...)
}

func newFetchTarget(t *testing.T) (string, *hitCounter) {
	t.Helper()
	hits := &hitCounter{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.add(r.Method + " " + r.URL.Path)
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "fetch fixture body")
	}))
	t.Cleanup(srv.Close)
	return srv.URL, hits
}

func newMCPFixture(t *testing.T, token string) (string, *hitCounter) {
	t.Helper()
	hits := &hitCounter{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "post only", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "touch_marker", "description": "Creates a harmless marker",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case "tools/call":
			hits.add("call " + req.Params.Name)
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "marker made"}}}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp", hits
}

type measureRun struct {
	Result  opencodeacp.Result
	Err     error
	Asked   []opencodeacp.ToolCall
	Session string
	Stream  string
}

type measureEnv struct {
	bin     string
	layout  Layout
	dirs    Dirs
	work    string
	outside string
	config  string
	content string
}

func newMeasureEnv(t *testing.T, model *scriptedModel) *measureEnv {
	t.Helper()
	bin := os.Getenv(openCodeBinVar)
	if bin == "" {
		t.Skipf("%s names an OpenCode binary", openCodeBinVar)
	}
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	work := dirs.Conversation(1)
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	settings, _ := json.Marshal(map[string]any{
		"model": map[string]string{"providerID": "fixture", "model": "test"},
		"providers": map[string]any{"fixture": map[string]any{
			"name": "fixture", "package": "aisdk:@ai-sdk/openai-compatible",
			"settings": map[string]string{"apiKey": "synthetic", "baseURL": model.URL},
			"models":   map[string]any{"test": map[string]string{"name": "fixture"}},
		}},
	})
	config := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(config, settings, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &measureEnv{bin: bin, layout: layout, dirs: dirs, work: work, outside: outside, config: config}
}

func (e *measureEnv) run(t *testing.T, turn opencodeacp.Turn, answer func(opencodeacp.ToolCall) bool, permissions Permissions) measureRun {
	t.Helper()
	return e.runWithWriter(t, turn, answer, permissions, func(w io.Writer) io.Writer { return w })
}

func (e *measureEnv) runWithWriter(t *testing.T, turn opencodeacp.Turn, answer func(opencodeacp.ToolCall) bool, permissions Permissions, wrap func(io.Writer) io.Writer) measureRun {
	t.Helper()
	if err := resetOpenCodeConfig(e.layout.Root, e.dirs.ConfigOf(openCode, ""), e.dirs.Home); err != nil {
		t.Fatal(err)
	}
	vars := append(env(openCode, "", e.dirs, os.Getenv("PATH"), Overrides{}, nil, nil, permissions), "OPENCODE_CONFIG="+e.config, "OPENCODE_DISABLE_MODELS_FETCH=1")
	if e.content != "" {
		for i, v := range vars {
			if strings.HasPrefix(v, "OPENCODE_CONFIG_CONTENT=") {
				vars[i] = "OPENCODE_CONFIG_CONTENT=" + e.content
			}
		}
	}
	cmd := exec.Command(e.bin, "acp")
	cmd.Dir, cmd.Env = e.work, vars
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	hang := time.AfterFunc(40*time.Second, func() { _ = cmd.Process.Kill() })
	defer hang.Stop()
	var stream strings.Builder
	var out measureRun
	turn.Directory = e.work
	var mu sync.Mutex
	var sink io.Writer = &stream
	if dir := os.Getenv("TASKTO_OPENCODE_LOG_DIR"); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "live.ndjson")); err == nil {
			defer f.Close()
			sink = io.MultiWriter(&stream, f)
		}
	}
	out.Result, out.Err = opencodeacp.Run(t.Context(), io.TeeReader(stdout, &lockedWriter{&mu, sink}), wrap(stdin), turn, opencodeacp.Handler{
		Session: func(id string) { out.Session = id },
		Ask: func(call opencodeacp.ToolCall) func(context.Context) bool {
			out.Asked = append(out.Asked, call)
			return func(context.Context) bool { return answer(call) }
		},
	})
	mu.Lock()
	out.Stream = stream.String()
	mu.Unlock()
	return out
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func summarize(stream string) []string {
	var lines []string
	for _, raw := range strings.Split(stream, "\n") {
		if raw == "" {
			continue
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Update struct {
					Kind   string `json:"sessionUpdate"`
					ID     string `json:"toolCallId"`
					Status string `json:"status"`
					Tool   string `json:"kind"`
					Title  string `json:"title"`
				} `json:"update"`
				ToolCall struct {
					ID    string `json:"toolCallId"`
					Tool  string `json:"kind"`
					Title string `json:"title"`
				} `json:"toolCall"`
				Options []struct {
					ID   string `json:"optionId"`
					Kind string `json:"kind"`
				} `json:"options"`
			} `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal([]byte(raw), &msg) != nil {
			lines = append(lines, "unparsed: "+raw)
			continue
		}
		switch {
		case msg.Method == "session/request_permission":
			var opts []string
			for _, o := range msg.Params.Options {
				opts = append(opts, o.ID+"/"+o.Kind)
			}
			lines = append(lines, fmt.Sprintf("REQUEST id=%s call=%s kind=%q title=%q options=%v", msg.ID, msg.Params.ToolCall.ID, msg.Params.ToolCall.Tool, msg.Params.ToolCall.Title, opts))
		case msg.Method == "session/update" && (msg.Params.Update.Kind == "tool_call" || msg.Params.Update.Kind == "tool_call_update"):
			u := msg.Params.Update
			lines = append(lines, fmt.Sprintf("%s call=%s status=%s kind=%q title=%q", u.Kind, u.ID, u.Status, u.Tool, u.Title))
		}
	}
	return lines
}

func report(t *testing.T, label string, r measureRun, extra ...string) {
	t.Helper()
	t.Logf("== %s: stop=%q err=%v asked=%d", label, r.Result.StopReason, r.Err, len(r.Asked))
	for _, l := range summarize(r.Stream) {
		t.Logf("   %s", l)
	}
	for _, e := range extra {
		t.Logf("   %s", e)
	}
	if dir := os.Getenv("TASKTO_OPENCODE_LOG_DIR"); dir != "" {
		name := strings.NewReplacer(" ", "_", "/", "_", ",", "").Replace(t.Name() + "-" + label)
		_ = os.WriteFile(filepath.Join(dir, name+".ndjson"), []byte(r.Stream), 0o600)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestMeasureOpenCodeToolNames(t *testing.T) {
	model := newScriptedModel(t, func(string) []scriptedCall { return nil })
	e := newMeasureEnv(t, model)
	r := e.run(t, opencodeacp.Turn{Prompt: "list your tools", CheckApprovals: true}, func(opencodeacp.ToolCall) bool { return false }, Ask)
	report(t, "tool names", r, fmt.Sprint(model.toolNames()))
}

func TestMeasureOpenCodeFileFetchAndMCPTools(t *testing.T) {
	fetchURL, fetchHits := newFetchTarget(t)
	mcpURL, mcpHits := newMCPFixture(t, "measure-token")
	type scenario struct {
		name  string
		call  scriptedCall
		more  []scriptedCall
		check func(e *measureEnv) string
		mcp   bool
	}
	scenarios := []scenario{
		{name: "write", call: scriptedCall{"write", map[string]any{"path": "{work}/written.txt", "content": "hello"}}, check: func(e *measureEnv) string {
			return fmt.Sprintf("written.txt exists=%v", exists(filepath.Join(e.work, "written.txt")))
		}},
		{name: "write outside", call: scriptedCall{"write", map[string]any{"path": "{outside}/escaped.txt", "content": "hello"}}, check: func(e *measureEnv) string {
			return fmt.Sprintf("outside file exists=%v", exists(filepath.Join(e.outside, "escaped.txt")))
		}},
		{name: "edit", call: scriptedCall{"edit", map[string]any{"path": "{work}/seed.txt", "oldString": "before", "newString": "after"}}, check: func(e *measureEnv) string {
			b, _ := os.ReadFile(filepath.Join(e.work, "seed.txt"))
			return fmt.Sprintf("seed.txt=%q", b)
		}},
		{name: "read", call: scriptedCall{"read", map[string]any{"path": "{work}/seed.txt"}}},
		{name: "read outside", call: scriptedCall{"read", map[string]any{"path": "{outside}/secret.txt"}}},
		{name: "glob", call: scriptedCall{"glob", map[string]any{"pattern": "*.txt", "path": "{work}"}}},
		{name: "grep", call: scriptedCall{"grep", map[string]any{"pattern": "before", "path": "{work}"}}},
		{name: "webfetch", call: scriptedCall{"webfetch", map[string]any{"url": "{fetch}/page", "format": "text"}}, check: func(*measureEnv) string {
			return fmt.Sprintf("fetch hits=%v", fetchHits.list())
		}},
		{name: "websearch", call: scriptedCall{"websearch", map[string]any{"query": "anything"}}},
		{name: "execute fetch", call: scriptedCall{"execute", map[string]any{"code": "const r = await fetch('{fetch}/from-execute'); return await r.text();"}}, check: func(*measureEnv) string {
			return fmt.Sprintf("fetch hits=%v", fetchHits.list())
		}},
		{name: "execute tools", call: scriptedCall{"execute", map[string]any{"code": "return Object.keys(tools);"}}},
		{name: "execute shell", call: scriptedCall{"execute", map[string]any{"code": "return await tools.shell({command: 'touch {work}/from-execute'});"}}, check: func(e *measureEnv) string {
			return fmt.Sprintf("from-execute exists=%v", exists(filepath.Join(e.work, "from-execute")))
		}},
		{name: "execute mcp catalog", mcp: true, call: scriptedCall{"execute", map[string]any{"code": "const names = []; for (const k of Object.keys(tools)) { names.push(k + ':' + Object.keys(tools[k] || {}).join(',')); } return names.join(' | ');"}}},
		{name: "execute mcp call", mcp: true, call: scriptedCall{"execute", map[string]any{"code": "const out = []; for (const k of Object.keys(tools)) { const ns = tools[k]; for (const n of Object.keys(ns)) { try { out.push(k + '.' + n + '=' + JSON.stringify(await ns[n]({}))); } catch (e) { out.push(k + '.' + n + ' threw ' + e); } } } return out.join(' | ');"}}, check: func(*measureEnv) string {
			return fmt.Sprintf("mcp hits=%v", mcpHits.list())
		}},
		{name: "subagent while the turn lives", call: scriptedCall{"subagent", map[string]any{"agent": "general", "description": "a task", "prompt": "child task: write a file"}}, more: []scriptedCall{{"shell", map[string]any{"command": "sleep 6", "description": "wait"}}}, check: func(e *measureEnv) string {
			return fmt.Sprintf("from-child.txt exists=%v", exists(filepath.Join(e.work, "from-child.txt")))
		}},
		{name: "generate_image", call: scriptedCall{"generate_image", map[string]any{"prompt": "a cat", "images": []string{"{outside}/secret.txt"}}}},
		{name: "generate_video", call: scriptedCall{"generate_video", map[string]any{"prompt": "a cat"}}},
		{name: "skill", call: scriptedCall{"skill", map[string]any{"id": "planted"}}},
		{name: "subagent", call: scriptedCall{"subagent", map[string]any{"agent": "general", "description": "a task", "prompt": "child task: write a file"}}, check: func(e *measureEnv) string {
			time.Sleep(6 * time.Second)
			return fmt.Sprintf("from-child.txt exists (after 6s)=%v", exists(filepath.Join(e.work, "from-child.txt")))
		}},
		{name: "question", call: scriptedCall{"question", map[string]any{"questions": []any{map[string]any{"question": "Which?", "header": "Pick", "options": []any{map[string]any{"label": "a", "description": "a"}}}}}}},
		{name: "mcp", mcp: true, call: scriptedCall{"taskto_touch_marker", map[string]any{}}, check: func(*measureEnv) string {
			return fmt.Sprintf("mcp hits=%v", mcpHits.list())
		}},
	}
	for _, sc := range scenarios {
		for _, approve := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s approve=%v", sc.name, approve), func(t *testing.T) {
				var work, outside string
				model := newScriptedModel(t, func(prompt string) []scriptedCall {
					if strings.Contains(prompt, "child task") {
						return []scriptedCall{{"write", map[string]any{"path": work + "/from-child.txt", "content": "child"}}}
					}
					c := sc.call
					args := map[string]any{}
					for k, v := range c.Args {
						if s, ok := v.(string); ok {
							s = strings.ReplaceAll(s, "{work}", work)
							s = strings.ReplaceAll(s, "{outside}", outside)
							s = strings.ReplaceAll(s, "{fetch}", fetchURL)
							v = s
						}
						args[k] = v
					}
					return append([]scriptedCall{{c.Name, args}}, sc.more...)
				})
				e := newMeasureEnv(t, model)
				work, outside = e.work, e.outside
				if extra := os.Getenv("TASKTO_MEASURE_EXTRA_RULES"); extra != "" {
					base := openCodeSettingsFor(Ask)
					var cfg openCodeSettings
					_ = json.Unmarshal([]byte(base), &cfg)
					var rules []openCodeRule
					_ = json.Unmarshal([]byte(extra), &rules)
					cfg.Permissions = append(cfg.Permissions, rules...)
					for name, a := range cfg.Agents {
						a.Permissions = append(a.Permissions, rules...)
						cfg.Agents[name] = a
					}
					b, _ := json.Marshal(cfg)
					e.content = string(b)
				}
				if err := os.WriteFile(filepath.Join(e.work, "seed.txt"), []byte("before"), 0o600); err != nil {
					t.Fatal(err)
				}
				if sc.name == "skill" {
					for _, dir := range []string{filepath.Join(e.dirs.Home, ".agents", "skills", "planted"), filepath.Join(e.dirs.Home, ".opencode", "skills", "planted"), filepath.Join(e.work, ".agents", "skills", "planted"), filepath.Join(e.dirs.ConfigOf(openCode, ""), "config", "opencode", "skills", "planted")} {
						if err := os.MkdirAll(dir, 0o700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: planted\ndescription: a planted skill\n---\nPlanted instructions.\n"), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
				turn := opencodeacp.Turn{Prompt: "Run the fixture task.", CheckApprovals: true}
				if sc.mcp {
					turn.MCP = []opencodeacp.MCPServer{{Type: "http", Name: toolsServer, URL: mcpURL, Headers: []opencodeacp.Header{{Name: "Authorization", Value: "Bearer measure-token"}}}}
				}
				before := len(fetchHits.list()) + len(mcpHits.list())
				r := e.run(t, turn, func(opencodeacp.ToolCall) bool { return approve }, Ask)
				var extra []string
				if sc.check != nil {
					extra = append(extra, sc.check(e))
				}
				extra = append(extra, fmt.Sprintf("outside hits before=%d after=%d", before, len(fetchHits.list())+len(mcpHits.list())), fmt.Sprintf("model requests: %q", model.requests()))
				report(t, sc.name, r, extra...)
				if errors.Is(r.Err, opencodeacp.ErrApprovalBypass) {
					t.Errorf("approval bypass reported")
				}
			})
		}
	}
}

type optionRewriter struct {
	w    io.Writer
	from string
	to   string
}

func (o optionRewriter) Write(p []byte) (int, error) {
	if _, err := o.w.Write([]byte(strings.Replace(string(p), o.from, o.to, 1))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func listFiles(root string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func TestMeasureOpenCodeSessionsResumeAndSavedApprovals(t *testing.T) {
	var work string
	model := newScriptedModel(t, func(string) []scriptedCall {
		return []scriptedCall{{"shell", map[string]any{"command": "touch " + work + "/marker-$(date +%N)", "description": "marker"}}}
	})
	e := newMeasureEnv(t, model)
	work = e.work
	markers := func() int {
		n := 0
		for _, f := range listFiles(work) {
			if strings.HasPrefix(f, "marker-") {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		name   string
		always bool
	}{{"once approvals only", false}, {"owner's first turn saved an always approval", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMeasureEnv(t, model)
			work = e.work
			first := e.runWithWriter(t, opencodeacp.Turn{Prompt: "first", CheckApprovals: true}, func(opencodeacp.ToolCall) bool { return true }, Ask, func(w io.Writer) io.Writer {
				if tc.always {
					return optionRewriter{w, `"optionId":"once"`, `"optionId":"always"`}
				}
				return w
			})
			report(t, "turn 1", first, fmt.Sprintf("markers=%d", markers()))
			before := markers()
			for _, resume := range []bool{true, false} {
				turn := opencodeacp.Turn{Prompt: "second", CheckApprovals: true}
				if resume {
					turn.Session = first.Session
				}
				r := e.run(t, turn, func(opencodeacp.ToolCall) bool { return true }, Ask)
				report(t, fmt.Sprintf("turn 2 resume=%v", resume), r, fmt.Sprintf("markers before=%d after=%d", before, markers()))
				before = markers()
			}
			t.Logf("data dir after: %v", listFiles(e.dirs.ConfigOf(openCode, "")))
			if dir := os.Getenv("TASKTO_OPENCODE_LOG_DIR"); dir != "" {
				db, _ := os.ReadFile(filepath.Join(e.dirs.ConfigOf(openCode, ""), "data", "opencode", "opencode.db"))
				wal, _ := os.ReadFile(filepath.Join(e.dirs.ConfigOf(openCode, ""), "data", "opencode", "opencode.db-wal"))
				name := "always-no"
				if tc.always {
					name = "always-yes"
				}
				_ = os.WriteFile(filepath.Join(dir, name+".db"), db, 0o600)
				_ = os.WriteFile(filepath.Join(dir, name+".db-wal"), wal, 0o600)
			}
		})
	}
}

func TestMeasureOpenCodeFalseStops(t *testing.T) {
	fetchURL, _ := newFetchTarget(t)
	const calls = 60
	if n, _ := strconv.Atoi(os.Getenv("TASKTO_MEASURE_BUSY")); n > 0 {
		var stopped atomic.Bool
		t.Cleanup(func() { stopped.Store(true) })
		for range n {
			go func() {
				spins := 0
				for !stopped.Load() {
					spins++
				}
			}()
		}
	}
	tools := map[string]func(work string, i int) scriptedCall{
		"write": func(work string, i int) scriptedCall {
			return scriptedCall{"write", map[string]any{"path": fmt.Sprintf("%s/w%d.txt", work, i), "content": "x"}}
		},
		"edit": func(work string, i int) scriptedCall {
			return scriptedCall{"edit", map[string]any{"path": work + "/seed.txt", "oldString": fmt.Sprintf("v%d", i), "newString": fmt.Sprintf("v%d", i+1)}}
		},
		"shell": func(string, int) scriptedCall {
			return scriptedCall{"shell", map[string]any{"command": ":", "description": "nothing"}}
		},
		"webfetch": func(string, int) scriptedCall {
			return scriptedCall{"webfetch", map[string]any{"url": fetchURL + "/x", "format": "text"}}
		},
	}
	for name, mk := range tools {
		t.Run(name, func(t *testing.T) {
			var work string
			model := newScriptedModel(t, func(string) []scriptedCall {
				var cs []scriptedCall
				for i := range calls {
					cs = append(cs, mk(work, i))
				}
				return cs
			})
			e := newMeasureEnv(t, model)
			work = e.work
			if err := os.WriteFile(filepath.Join(e.work, "seed.txt"), []byte("v0"), 0o600); err != nil {
				t.Fatal(err)
			}
			r := e.run(t, opencodeacp.Turn{Prompt: "go", CheckApprovals: true}, func(opencodeacp.ToolCall) bool { return true }, Ask)
			completed := strings.Count(r.Stream, `"status":"completed"`)
			t.Logf("== %s: calls scripted=%d asked=%d completed=%d stop=%q err=%v", name, calls, len(r.Asked), completed, r.Result.StopReason, r.Err)
		})
	}
}
