package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type agentLogin int

const (
	loginUnknown agentLogin = iota
	loginMissing
	loginPresent
)

type agentFound struct {
	address string
	shown   string
	mark    string
	login   agentLogin
}

func (f agentFound) pointsTo(address string) bool { return address != "" && f.address == address }

func (f agentFound) stateFor(address string) agentState {
	switch {
	case f.mark == "":
		return agentAbsent
	case !f.pointsTo(address):
		return agentElsewhere
	case f.login == loginPresent:
		return agentSignedIn
	case f.login == loginMissing:
		return agentSignedOut
	}
	return agentAdded
}

type agentStep struct {
	args     []string
	terminal bool
	optional bool
}

type agentKind struct {
	name   string
	home   string
	folder string
	config string
	add    func(address string) []agentStep
	signIn agentStep
	remove []agentStep
	look   func(context.Context, agentProgram) (agentFound, error)
}

var agentKinds = []agentKind{
	{
		name: "claude", home: "CLAUDE_CONFIG_DIR", config: ".claude.json",
		add: func(address string) []agentStep {
			return []agentStep{
				{args: []string{"mcp", "add", "--transport", "http", "--scope", "user", agentEntry, address}},
				{args: []string{"mcp", "login", agentEntry}, terminal: true},
			}
		},
		signIn: agentStep{args: []string{"mcp", "login", agentEntry}, terminal: true},
		remove: []agentStep{{args: []string{"mcp", "remove", "--scope", "user", agentEntry}}},
		look:   lookAtClaude,
	},
	{
		name: "codex", home: "CODEX_HOME", folder: ".codex", config: "config.toml",
		add: func(address string) []agentStep {
			return []agentStep{{args: []string{"mcp", "add", agentEntry, "--url", address}}}
		},
		signIn: agentStep{args: []string{"mcp", "login", agentEntry}},
		remove: []agentStep{{args: []string{"mcp", "logout", agentEntry}, optional: true}, {args: []string{"mcp", "remove", agentEntry}}},
		look:   lookAtCodex,
	},
}

func agentNamed(name string) (agentKind, bool) {
	at := slices.IndexFunc(agentKinds, func(kind agentKind) bool { return kind.name == name })
	if at < 0 {
		return agentKind{}, false
	}
	return agentKinds[at], true
}

func (k agentKind) file() string {
	if dir := os.Getenv(k.home); dir != "" {
		return filepath.Join(dir, k.config)
	}
	return filepath.Join("~", k.folder, k.config)
}

func (k agentKind) connect(entry agentFound, address string) []agentStep {
	if entry.pointsTo(address) {
		return []agentStep{k.signIn}
	}
	if entry.mark == "" {
		return k.add(address)
	}
	return slices.Concat(k.remove, k.add(address))
}

const (
	claudeHasNone = `No MCP server named "` + agentEntry + `"`
	codexHasNone  = `No MCP server named '` + agentEntry + `'`
)

func lookAtClaude(ctx context.Context, at agentProgram) (agentFound, error) {
	out, said, err := at.ask(ctx, "mcp", "get", agentEntry)
	if err != nil {
		if strings.Contains(out+said, claudeHasNone) {
			return agentFound{}, nil
		}
		return agentFound{}, errAgentUnread
	}
	return readClaudeEntry(out)
}

func readClaudeEntry(out string) (agentFound, error) {
	first, rest, _ := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n")
	if first != agentEntry+":" {
		return agentFound{}, errAgentUnread
	}
	fields, own := map[string]string{}, true
	var marked []string
	for line := range strings.Lines(rest) {
		line = strings.TrimRight(line, "\n")
		if line == "" {
			break
		}
		name, value, found := strings.Cut(strings.TrimPrefix(line, "  "), ":")
		if name == "Status" || name == "Issue" {
			fields[name] = strings.TrimSpace(value)
			continue
		}
		marked = append(marked, line)
		if !found || strings.HasPrefix(name, " ") {
			continue
		}
		fields[name] = strings.TrimSpace(value)
		own = own && !setByHand(name)
	}
	if fields["Scope"] == "" || fields["Type"] == "" {
		return agentFound{}, errAgentUnread
	}
	entry := agentFound{mark: markOf(strings.Join(marked, "\n")), shown: withoutSecrets(fields["URL"])}
	if entry.shown == "" {
		entry.shown = fields["Command"]
	}
	if own && fields["Type"] == "http" && strings.HasPrefix(fields["Scope"], "User config") {
		entry.address = fields["URL"]
	}
	switch status := fields["Status"]; {
	case strings.HasSuffix(status, "Needs authentication"):
		entry.login = loginMissing
	case strings.HasSuffix(status, "Connected"):
		entry.login = loginPresent
	}
	return entry, nil
}

func setByHand(field string) bool {
	return field == "Command" || field == "Environment" || strings.Contains(strings.ToLower(field), "header")
}

type codexEntry struct {
	Name      string `json:"name"`
	Enabled   *bool  `json:"enabled"`
	Transport struct {
		Type    string `json:"type"`
		URL     string `json:"url"`
		Command string `json:"command"`
		Bearer  any    `json:"bearer_token_env_var"`
		Headers any    `json:"http_headers"`
		FromEnv any    `json:"env_http_headers"`
		Helper  any    `json:"http_headers_helper"`
	} `json:"transport"`
}

func lookAtCodex(ctx context.Context, at agentProgram) (agentFound, error) {
	out, said, err := at.ask(ctx, "mcp", "get", agentEntry, "--json")
	if err != nil {
		if strings.Contains(said, codexHasNone) {
			return agentFound{}, nil
		}
		return agentFound{}, errAgentUnread
	}
	entry, err := readCodexEntry(out)
	if err != nil || entry.address == "" {
		return entry, err
	}
	if list, _, err := at.ask(ctx, "mcp", "list", "--json"); err == nil {
		entry.login = readCodexLogin(list)
	}
	return entry, nil
}

func readCodexEntry(out string) (agentFound, error) {
	var read codexEntry
	if json.Unmarshal([]byte(out), &read) != nil || read.Name != agentEntry || read.Transport.Type == "" {
		return agentFound{}, errAgentUnread
	}
	entry, to := agentFound{mark: markOf(out), shown: withoutSecrets(read.Transport.URL)}, read.Transport
	if entry.shown == "" {
		entry.shown = to.Command
	}
	plain := to.Bearer == nil && to.Headers == nil && to.FromEnv == nil && to.Helper == nil
	if plain && to.Type == "streamable_http" && (read.Enabled == nil || *read.Enabled) {
		entry.address = to.URL
	}
	return entry, nil
}

func readCodexLogin(out string) agentLogin {
	var list []struct {
		Name string `json:"name"`
		Auth string `json:"auth_status"`
	}
	if json.Unmarshal([]byte(out), &list) != nil {
		return loginUnknown
	}
	for _, entry := range list {
		if entry.Name != agentEntry {
			continue
		}
		switch entry.Auth {
		case "o_auth":
			return loginPresent
		case "not_logged_in":
			return loginMissing
		}
	}
	return loginUnknown
}

func markOf(entry string) string {
	sum := sha256.Sum256([]byte(entry))
	return hex.EncodeToString(sum[:])
}

func withoutSecrets(address string) string {
	if address == "" {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return "?"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}
