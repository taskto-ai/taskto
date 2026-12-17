//go:build unix

package clitest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const AntigravityModels = "gemini-4-hydrogen-medium  Gemini 4 Hydrogen (Medium)\ngemini-4-neon-high  Gemini 4 Neon (High)\ngemini-pro-orchestrator  Orchestrator\n"

const AntigravityUsage = `{"gemini-weekly":{"remaining_fraction":0.5,"reset_time":"%s","reset_in_seconds":%d}}`

var agyCode = regexp.MustCompile(`^[A-Za-z0-9]+$`)

func (f *fake) antigravity(args []string) int {
	switch {
	case len(args) == 2 && args[0] == "acp" && args[1] == "--login":
		f.recordTo("auth.jsonl", "login")
		fmt.Println("Open https://accounts.google.com/o/oauth2/v2/auth?client=agy and paste the code:")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if !agyCode.MatchString(strings.TrimSpace(line)) {
			fmt.Fprintln(os.Stderr, "the code was refused")
			return 1
		}
		_ = os.WriteFile(filepath.Join(f.config, "auth.json"), []byte(`{"fake":true}`), 0o600)
		return 0
	case len(args) == 2 && args[0] == "login" && args[1] == "--status":
		if f.signedIn() {
			return 0
		}
		return 1
	case len(args) == 1 && args[0] == "logout":
		f.recordTo("auth.jsonl", "logout")
		_ = os.Remove(filepath.Join(f.config, "auth.json"))
		return 0
	case len(args) == 1 && args[0] == "models":
		if !f.signedIn() {
			fmt.Fprintln(os.Stderr, "not signed in")
			return 1
		}
		models := AntigravityModels
		if f.scenario.Models != "" {
			models = f.scenario.Models
		}
		fmt.Print(models)
		return 0
	case len(args) == 2 && args[0] == "usage" && args[1] == "--json":
		if !f.signedIn() {
			return 1
		}
		time.Sleep(time.Duration(f.scenario.UsageSleepMS) * time.Millisecond)
		fmt.Print(f.scenario.Usage)
		return 0
	}
	return f.antigravityTurn(args)
}

func (f *fake) antigravityTurn(args []string) int {
	if !f.signedIn() {
		fmt.Fprintln(os.Stderr, "not signed in: please sign in again")
		return 1
	}
	var input struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	line, _ := bufio.NewReader(os.Stdin).ReadBytes('\n')
	if json.Unmarshal(line, &input) != nil || input.Event != "user" {
		fmt.Fprintln(os.Stderr, "unsupported input")
		return 2
	}
	f.record(input.Message.Content)
	session := uuid()
	for i, a := range args {
		if a == "--conversation" && i+1 < len(args) {
			session = args[i+1]
		}
	}
	if f.scenario.Fail != "" {
		fmt.Fprintln(os.Stderr, f.scenario.Fail)
		return 1
	}
	cwd, _ := os.Getwd()
	answer := f.scenario.Answer
	if answer == "" {
		answer = "echo: " + input.Message.Content
	}
	f.emit(map[string]any{"event": "init", "conversation_id": session, "init": map[string]any{"cwd": cwd, "tools": []string{"run_command"}, "permission_mode": "request-review"}})
	f.emit(map[string]any{"event": "step_update", "step_update": map[string]any{"conversation_id": session, "step_index": 0, "state": "DONE", "step_type": "user_input"}})
	f.emit(map[string]any{"event": "step_update", "step_update": map[string]any{"conversation_id": session, "step_index": 2, "state": "DONE", "step_type": "agent_response", "text_delta": answer}})
	f.emit(map[string]any{"event": "result", "result": map[string]any{
		"conversation_id": session, "status": "SUCCESS", "response": answer, "duration_seconds": 0.5, "num_turns": 1,
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "thinking_tokens": 0, "cache_read_tokens": 0, "total_tokens": 15},
	}})
	return 0
}
