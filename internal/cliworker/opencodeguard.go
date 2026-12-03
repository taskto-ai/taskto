package cliworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliworker/opencodeacp"
)

var openCodeAgents = []string{"build", "plan", "general", "explore", "compaction", "summary", "title"}

type openCodeRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

type openCodeAgent struct {
	Permissions []openCodeRule `json:"permissions"`
}

type openCodeSettings struct {
	Permissions []openCodeRule           `json:"permissions"`
	Agents      map[string]openCodeAgent `json:"agents"`
}

func openCodeSettingsFor(p Permissions) string {
	effect := "ask"
	if p == AllowAll {
		effect = "allow"
	}
	rules := []openCodeRule{{Action: "*", Resource: "*", Effect: effect}}
	s := openCodeSettings{Permissions: rules, Agents: make(map[string]openCodeAgent, len(openCodeAgents))}
	for _, name := range openCodeAgents {
		s.Agents[name] = openCodeAgent{Permissions: rules}
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func openCodeEnv(p Permissions) []string {
	return []string{
		"OPENCODE_CONFIG_CONTENT=" + openCodeSettingsFor(p),
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_CONFIG_PROJECT_DISABLE=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1",
		"OPENCODE_DISABLE_AUTOUPDATE=1",
	}
}

func openCodeOverrides(extra []string) []string {
	var kept []string
	for _, kv := range extra {
		name, _, _ := strings.Cut(kv, "=")
		if name == "HOME" || name == "TMPDIR" || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "OPENCODE_") {
			continue
		}
		kept = append(kept, kv)
	}
	return kept
}

func resetOpenCodeConfig(layoutRoot, slotRoot, home string) error {
	if err := noLinks(layoutRoot, slotRoot); err != nil {
		return err
	}
	if err := noLinks(layoutRoot, home); err != nil {
		return err
	}
	if err := clearBelow(slotRoot, "config"); err != nil {
		return err
	}
	if err := clearBelow(home, ".opencode"); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(slotRoot, "config"), 0o700)
}

func noLinks(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("a directory outside the worker's layout")
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("a linked directory in the way")
		}
	}
	return nil
}

func clearBelow(base, name string) error {
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func settleOpenCode(done Event, bypassed bool, stopped stopReason, cancelled, waitFailed bool, timeout time.Duration) Event {
	switch {
	case bypassed:
		done.Status, done.Text = StatusFailed, opencodeacp.ErrApprovalBypass.Error()
	case stopped == stopByTimeout:
		done.Status, done.Text = StatusFailed, fmt.Sprintf("the CLI ran longer than %s and was stopped", timeout)
	case stopped == stopByUser || cancelled:
		done.Status, done.Text = StatusStopped, "stopped"
	case done.Status == StatusOK && waitFailed:
		done.Status, done.Text = StatusFailed, "OpenCode exited unsuccessfully"
	}
	return done
}
