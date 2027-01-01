//go:build linux

package cliworker_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

func TestImageCodexRunsToolsOnItsDefaultModel(t *testing.T) {
	if os.Getenv("TASKTO_CLI_IMAGE_TOOLS") != "1" {
		t.Skip("set TASKTO_CLI_IMAGE_TOOLS=1 in the CLI worker image to run its Codex against a stand-in for OpenAI's API")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the image test needs root to run the worker as separate users")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprintf("allow-%t", allow), func(t *testing.T) {
			model := &codeModeModel{command: "echo harmless-ok | tee proof.txt"}
			srv := httptest.NewServer(model)
			t.Cleanup(srv.Close)
			h := newIsolatedWith(t, func(cfg *cliworker.Config, _ string) {
				cfg.Bins = map[cliworker.CLI]string{cliworker.Codex: codex}
				cfg.Path = os.Getenv("PATH")
				cfg.TurnTimeout = time.Minute
				cfg.Overrides = map[cliworker.CLI]cliworker.Overrides{cliworker.Codex: {
					Env: []string{"STANDIN_KEY=synthetic"},
					CodexConfig: strings.Join([]string{
						`model_provider = "standin"`,
						"[model_providers.standin]",
						`name = "Stand-in"`,
						"base_url = " + quote(srv.URL+"/v1"),
						`env_key = "STANDIN_KEY"`,
						`wire_api = "responses"`,
					}, "\n"),
				}}
			})
			turn, _, err := h.w.Start(spec(fmt.Sprintf("image-codex-%t", allow), 1, cliworker.Codex, "Run the harmless command."))
			if err != nil {
				t.Fatal(err)
			}
			q := question(t, h.w, 1)
			if !strings.Contains(q.Input, "harmless-ok") {
				t.Errorf("the question doesn't show the command: %+v", q)
			}
			if err := h.w.Answer(acct(1), 7, q.ID, allow); err != nil {
				t.Fatal(err)
			}
			events := waitDone(t, turn, time.Minute)
			if done := last(events); done.Status != cliworker.StatusOK {
				t.Fatalf("turn: %+v", done)
			}
			proof := exec.CommandContext(t.Context(), "/usr/bin/find", ".", "-maxdepth", "1", "-name", "proof.txt", "-print")
			proof.Dir = h.home(1).Conversation(7)
			proof.SysProcAttr = &syscall.SysProcAttr{Credential: h.credential(t, 1)}
			files, err := proof.Output()
			if err != nil {
				t.Fatalf("check for proof.txt as the conversation owner: %v", err)
			}
			if present := len(files) != 0; present != allow {
				t.Errorf("proof.txt exists = %t, want %t", present, allow)
			}
			name, output := model.seen()
			t.Logf("default model %q, tool output %s", name, output)
			if name == "" {
				t.Error("Codex named no default model")
			}
			if ran := strings.Contains(output, `\"exit_code\":0`) && strings.Contains(output, "harmless-ok"); ran != allow {
				t.Errorf("the tool ran = %t, want %t; its output %s; events %+v", ran, allow, output, events)
			}
		})
	}
}

type codeModeModel struct {
	command string

	mu            sync.Mutex
	model, output string
}

func (m *codeModeModel) seen() (model, output string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.model, m.output
}

func (m *codeModeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Model string `json:"model"`
		Input []struct {
			Type   string          `json:"type"`
			Output json.RawMessage `json:"output"`
		} `json:"input"`
	}
	body, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	item := map[string]any{
		"type": "custom_tool_call", "id": "ctc_1", "call_id": "call_1", "name": "exec",
		"input": "text(await tools.exec_command({cmd: " + quote(m.command) + "}));",
	}
	m.mu.Lock()
	m.model = req.Model
	for _, in := range req.Input {
		if in.Type == "custom_tool_call_output" {
			m.output = string(in.Output)
			item = map[string]any{"type": "message", "role": "assistant", "id": "msg_1", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}
		}
	}
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "resp_1"}},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": map[string]any{"id": "resp_1", "usage": map[string]any{
			"input_tokens": 1, "output_tokens": 1, "total_tokens": 2,
			"input_tokens_details": map[string]any{"cached_tokens": 0}, "output_tokens_details": map[string]any{"reasoning_tokens": 0},
		}}},
	} {
		b, _ := json.Marshal(e)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], b)
	}
}
