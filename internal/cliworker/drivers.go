package cliworker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type command struct {
	args       []string
	promptFile bool
}

func turnCommand(spec TurnSpec) command {
	switch spec.CLI {
	case openCode:
		return command{args: []string{"acp"}}
	case Claude:
		mode := "default"
		if spec.Permissions == AllowAll {
			mode = "bypassPermissions"
		}
		args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", mode, "--setting-sources", "user"}
		args = append(args, "--strict-mcp-config")
		if spec.Tools != nil {
			args = append(args, "--mcp-config", toolsFilePlaceholder)
		}
		if spec.Resume {
			args = append(args, "--resume", spec.Session)
		} else {
			args = append(args, "--session-id", spec.Session)
		}
		if spec.Model != "" {
			args = append(args, "--model", spec.Model)
		}
		args = append(args, effortArgs(Claude, spec.Effort)...)
		args = append(args, webOffArgs(spec)...)
		return command{args: args}
	case Codex:
		args := []string{"exec", "--json", "--skip-git-repo-check", "--dangerously-bypass-hook-trust"}
		if spec.Model != "" {
			args = append(args, "--model", spec.Model)
		}
		args = append(args, effortArgs(Codex, spec.Effort)...)
		args = append(args, webOffArgs(spec)...)
		if spec.Resume {
			args = append(args, "resume", spec.Session)
		}
		return command{args: append(args, "-")}
	default:
		args := []string{"--prompt-file", promptFilePlaceholder, "--output-format", "streaming-messages-json", "--permission-mode", "bypassPermissions", "--no-auto-update"}
		if spec.Resume {
			args = append(args, "-r", spec.Session)
		} else {
			args = append(args, "-s", spec.Session)
		}
		if spec.Model != "" {
			args = append(args, "-m", spec.Model)
		}
		args = append(args, effortArgs(Grok, spec.Effort)...)
		return command{args: args, promptFile: true}
	}
}

func webOffArgs(spec TurnSpec) []string {
	if !spec.AwaitsStart {
		return nil
	}
	switch spec.CLI {
	case Claude:
		return []string{"--disallowedTools", "WebFetch,WebSearch"}
	case Codex:
		return []string{"-c", `web_search="disabled"`}
	}
	return nil
}

type Overrides struct {
	Env         []string
	CodexConfig string
}

func env(cli CLI, slot Slot, dirs Dirs, path string, o Overrides, proxy *Proxy, tools *Tools, permissions Permissions) []string {
	vars := []string{
		"PATH=" + path,
		"HOME=" + dirs.Home,
		"LANG=C.UTF-8",
		"TMPDIR=" + dirs.Tmp,
	}
	switch cli {
	case Claude:
		vars = append(vars,
			"CLAUDE_CONFIG_DIR="+dirs.ConfigOf(Claude, slot),
			"DISABLE_AUTOUPDATER=1",
			"DISABLE_TELEMETRY=1",
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		)
	case Codex:
		vars = append(vars, "CODEX_HOME="+dirs.ConfigOf(Codex, slot))
	case Grok:
		vars = append(vars, "GROK_HOME="+dirs.ConfigOf(Grok, slot), "GROK_DISABLE_AUTOUPDATER=1")
	case Antigravity:
		vars = mergeEnv(vars, []string{"HOME=" + dirs.ConfigOf(Antigravity, slot)})
	case openCode:
		root := dirs.ConfigOf(openCode, slot)
		vars = append(vars, "XDG_CONFIG_HOME="+filepath.Join(root, "config"),
			"XDG_DATA_HOME="+filepath.Join(root, "data"), "XDG_CACHE_HOME="+filepath.Join(root, "cache"),
			"XDG_STATE_HOME="+filepath.Join(root, "state"))
	}
	vars = append(vars, proxyEnv(cli, proxy)...)
	if tools != nil && cli != openCode {
		vars = append(vars, toolsTokenVar+"="+tools.Token)
	}
	if cli == openCode {
		return mergeEnv(mergeEnv(vars, openCodeOverrides(o.Env)), openCodeEnv(permissions))
	}
	return mergeEnv(vars, o.Env)
}

const (
	toolsServer          = "taskto"
	toolsTokenVar        = "TASKTO_TOOLS_TOKEN"
	toolsFile            = "taskto-mcp.json"
	toolsFilePlaceholder = "{mcp-config}"
	toolsTimeout         = 120
)

const toolsHeader = "Bearer ${" + toolsTokenVar + "}"

func writeClaudeTools(config string, t *Tools) error {
	path := filepath.Join(config, toolsFile)
	if t == nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{toolsServer: map[string]any{
		"type": "http", "url": t.URL, "headers": map[string]string{"Authorization": toolsHeader},
	}}}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'))
}

func toolsTOML(cli CLI, t *Tools) string {
	lines := []string{"[mcp_servers." + toolsServer + "]", "url = " + tomlString(t.URL)}
	if cli == Codex {
		lines = append(lines, "bearer_token_env_var = "+tomlString(toolsTokenVar), `default_tools_approval_mode = "approve"`)
	} else {
		lines = append(lines, "headers = { Authorization = "+tomlString(toolsHeader)+" }")
	}
	lines = append(lines, "startup_timeout_sec = 20", fmt.Sprintf("tool_timeout_sec = %d", toolsTimeout))
	return strings.Join(lines, "\n")
}

const proxyCodexKey = "TASKTO_PROXY_TOKEN"

func proxyEnv(cli CLI, p *Proxy) []string {
	if p == nil {
		return nil
	}
	switch cli {
	case Claude:
		vars := []string{"ANTHROPIC_BASE_URL=" + p.base() + "/cli-proxy", "ANTHROPIC_AUTH_TOKEN=" + p.Token}
		if p.Model != "" {
			vars = append(vars, "ANTHROPIC_MODEL="+p.Model, "ANTHROPIC_SMALL_FAST_MODEL="+p.Model, "ANTHROPIC_DEFAULT_HAIKU_MODEL="+p.Model)
		}
		return vars
	case Codex:
		return []string{proxyCodexKey + "=" + p.Token}
	default:
		base := p.base() + "/cli-proxy/v1"
		return []string{"XAI_API_KEY=" + p.Token, "GROK_XAI_API_BASE_URL=" + base, "GROK_CLI_CHAT_PROXY_BASE_URL=" + base}
	}
}

func proxyCodexConfig(p *Proxy) string {
	lines := []string{
		`model_provider = "taskto"`,
		"[model_providers.taskto]",
		`name = "taskto.ai shared account"`,
		"base_url = " + tomlString(p.base()+"/cli-proxy/v1"),
		`env_key = "` + proxyCodexKey + `"`,
		`wire_api = "responses"`,
	}
	if p.Model != "" {
		lines = append([]string{"model = " + tomlString(p.Model)}, lines...)
	}
	return strings.Join(lines, "\n")
}

func mergeEnv(base, extra []string) []string {
	var out []string
	replaced := map[string]bool{}
	for _, kv := range extra {
		name, _, _ := strings.Cut(kv, "=")
		replaced[name] = true
	}
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if !replaced[name] {
			out = append(out, kv)
		}
	}
	return append(out, extra...)
}

type keptTools struct {
	any bool
	url string
}

func (k keptTools) on() bool { return k.any || k.url != "" }

func prepare(cli CLI, slot Slot, dirs Dirs, o Overrides, sandbox string, proxy *Proxy, tools *Tools, keep keptTools, approve []string) error {
	if cli == openCode || cli == Antigravity {
		return nil
	}
	config := dirs.ConfigOf(cli, slot)
	files, err := configFiles(cli, o, sandbox, proxy, tools, approve, shellJoin)
	if err != nil {
		return err
	}
	for _, f := range files {
		if keep.on() && sameButForTools(cli, config, f, keep) {
			continue
		}
		if err := writeFileAtomic(filepath.Join(config, f.name), f.data); err != nil {
			return err
		}
	}
	if cli == Claude && !keep.on() {
		return writeClaudeTools(config, tools)
	}
	return nil
}

func sameButForTools(cli CLI, config string, want configFile, keep keptTools) bool {
	root, err := os.OpenRoot(config)
	if err != nil {
		return false
	}
	defer root.Close()
	have, err := root.ReadFile(want.name)
	if err != nil {
		return false
	}
	rest, ok := bytes.CutPrefix(have, want.data)
	return ok && (len(rest) == 0 || cli != Claude && ourTools(cli, string(rest), keep))
}

func ourTools(cli CLI, text string, keep keptTools) bool {
	if !keep.any {
		return text == toolsTOML(cli, &Tools{URL: keep.url})+"\n"
	}
	_, after, _ := strings.Cut(text, "\nurl = ")
	quoted, _, _ := strings.Cut(after, "\n")
	var url string
	return json.Unmarshal([]byte(quoted), &url) == nil && text == toolsTOML(cli, &Tools{URL: url})+"\n"
}

type configFile struct {
	name string
	data []byte
}

func configFiles(cli CLI, o Overrides, sandbox string, proxy *Proxy, tools *Tools, approve []string, quote func([]string) string) ([]configFile, error) {
	hooks, err := hookFile(cli, approve, tools, quote)
	if err != nil {
		return nil, err
	}
	files := []configFile{hooks}
	if cli != Codex {
		return files, nil
	}
	if sandbox == "" {
		sandbox = "workspace-write"
	}
	lines := []string{
		"# Written by taskto.ai for every run; changes here are replaced.",
		`approval_policy = "never"`,
		`sandbox_mode = "` + sandbox + `"`,
		"check_for_update_on_startup = false",
	}
	if proxy != nil {
		lines = append(lines, proxyCodexConfig(proxy))
	}
	if o.CodexConfig != "" {
		lines = append(lines, o.CodexConfig)
	}
	if tools != nil {
		lines = append(lines, toolsTOML(Codex, tools))
	}
	return append(files, configFile{"config.toml", []byte(strings.Join(lines, "\n") + "\n")}), nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	return nil
}

func hookFile(cli CLI, approve []string, tools *Tools, quote func([]string) string) (configFile, error) {
	switch cli {
	case Claude, Codex:
		event, file := hookPermissionRequest, "settings.json"
		if cli == Codex {
			event, file = hookPreToolUse, "hooks.json"
		}
		hooks := map[string]any{}
		if len(approve) > 0 {
			hooks[event] = []any{map[string]any{
				"matcher": "*",
				"hooks":   []any{map[string]any{"type": "command", "command": quote(approve), "timeout": hookTimeout}},
			}}
		}
		b, err := json.MarshalIndent(map[string]any{"hooks": hooks}, "", "  ")
		if err != nil {
			return configFile{}, err
		}
		return configFile{file, append(b, '\n')}, nil
	default:
		lines := []string{"# Written by taskto.ai for every run; changes here are replaced."}
		if len(approve) > 0 {
			args := make([]string, 0, len(approve)-1)
			for _, a := range approve[1:] {
				args = append(args, tomlString(a))
			}
			lines = append(lines,
				"[[hooks.PreToolUse]]",
				fmt.Sprintf("hooks = [ { type = \"command\", command = %s, args = [%s], timeout = %d, failClosed = true } ]",
					tomlString(approve[0]), strings.Join(args, ", "), hookTimeout),
			)
		}
		if tools != nil {
			lines = append(lines, toolsTOML(Grok, tools))
		}
		return configFile{"config.toml", []byte(strings.Join(lines, "\n") + "\n")}, nil
	}
}

func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func tomlString(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(b.String())
}
