package cliworker

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxToolText  = 2 << 10
	maxEventText = 64 << 10
)

type parser struct {
	cli  CLI
	emit func(Event)

	answer   string
	failed   string
	login    bool
	result   bool
	activity bool
	counted  bool
	last     *Tokens
	model    string
	tools    map[string]string
	inputs   map[string]string
}

func newParser(cli CLI, emit func(Event)) *parser {
	p := &parser{cli: cli, tools: map[string]string{}, inputs: map[string]string{}}
	p.emit = func(e Event) {
		if e.Type == EventText || e.Type == EventThinking || e.Type == EventTool {
			p.activity = true
		}
		emit(e)
	}
	return p
}

var authFailure = regexp.MustCompile(`(?i)\b401 unauthori[sz]ed|status:? 401\b|invalid api key|please run /login|oauth token (has )?expired|(access|auth|oauth) token (has )?(expired|been revoked)|authentication_failed|not (logged|signed) in\b|(log|sign) in again|refresh token (was )?(already used|reused|expired|revoked|invalid)`)

var usageLimit = regexp.MustCompile(`(?i)usage limit reached|you['’]ve (reached|hit) your [a-z '’]{0,30}limit|out of usage credits`)

func (p *parser) limitReached(msg string) {
	p.emit(Event{Type: EventUsage, Limits: []Limit{{Window: "plan", Status: "rejected", Detail: cut(msg, maxToolText)}}})
}

func (p *parser) line(b []byte) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(b, &head) != nil || head.Type == "" {
		return
	}
	if p.cli == Codex {
		p.codex(head.Type, b)
	} else {
		p.streamJSON(head.Type, b)
	}
}

func (p *parser) noteModel(model string) {
	if m := reportedModel(model); m != "" {
		p.model = m
	}
}

var reportedModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)

func reportedModel(model string) string {
	if model == "unknown" || !reportedModelPattern.MatchString(model) {
		return ""
	}
	return model
}

func (p *parser) loginRequired(detail string) {
	if p.login {
		return
	}
	p.login = true
	p.emit(Event{Type: EventLoginRequired, Text: cut(detail, maxToolText)})
}

func (p *parser) streamJSON(typ string, b []byte) {
	switch typ {
	case "system":
		var e struct {
			Subtype     string `json:"subtype"`
			SessionID   string `json:"session_id"`
			Model       string `json:"model"`
			Error       string `json:"error"`
			ErrorStatus int    `json:"error_status"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		switch e.Subtype {
		case "init":
			p.noteModel(e.Model)
			if e.SessionID != "" {
				p.emit(Event{Type: EventSession, Session: e.SessionID})
			}
		case "api_retry":
			if e.Error == "authentication_failed" || e.ErrorStatus == 401 {
				p.loginRequired("the CLI's login was refused (" + e.Error + ")")
				return
			}
			p.emit(Event{Type: EventNotice, Text: "retrying the request: " + e.Error})
		}
	case "assistant":
		var e struct {
			Error           string          `json:"error"`
			ParentToolUseID json.RawMessage `json:"parent_tool_use_id"`
			Message         struct {
				Model   string            `json:"model"`
				Content []json.RawMessage `json:"content"`
				Usage   *claudeUsage      `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		if len(e.ParentToolUseID) == 0 || string(e.ParentToolUseID) == "null" {
			p.noteModel(e.Message.Model)
		}
		if p.cli == Claude && e.Message.Usage != nil && (len(e.ParentToolUseID) == 0 || string(e.ParentToolUseID) == "null") {
			if last := e.Message.Usage.call(); last != nil {
				p.last = last
			}
		}
		if e.Error == "authentication_failed" {
			p.loginRequired("the CLI's login was refused")
			return
		}
		if e.Error == "rate_limit" {
			p.limitReached(contentTextOf(e.Message.Content))
		}
		for _, raw := range e.Message.Content {
			p.assistantBlock(raw)
		}
	case "user":
		var e struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		var blocks []struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
		}
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			return
		}
		for _, bl := range blocks {
			if bl.Type != "tool_result" {
				continue
			}
			status := "completed"
			if bl.IsError {
				status = "failed"
			}
			text := contentText(bl.Content)
			name, input := p.tools[bl.ToolUseID], p.inputs[bl.ToolUseID]
			ok := !bl.IsError
			p.emit(Event{Type: EventTool, Tool: &Tool{
				ID: bl.ToolUseID, Name: name, Status: status,
				Output: cut(text, maxToolText), Saved: savedApp(name, input, text, ok), Changed: changedOf(name, input, text, ok),
			}})
		}
	case "rate_limit_event":
		var e struct {
			Info struct {
				Status        string   `json:"status"`
				ResetsAt      *int64   `json:"resetsAt"`
				RateLimitType string   `json:"rateLimitType"`
				Utilization   *float64 `json:"utilization"`
			} `json:"rate_limit_info"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		l := Limit{Window: e.Info.RateLimitType, Status: e.Info.Status, ResetsAt: unixTime(e.Info.ResetsAt)}
		if l.Window == "" {
			l.Window = "unknown"
		}
		if e.Info.Utilization != nil {
			pct := *e.Info.Utilization * 100
			l.UsedPercent = &pct
		}
		p.emit(Event{Type: EventUsage, Limits: []Limit{l}})
	case "result":
		var e struct {
			Subtype        string            `json:"subtype"`
			IsError        bool              `json:"is_error"`
			Result         string            `json:"result"`
			APIErrorStatus *int              `json:"api_error_status"`
			Errors         []json.RawMessage `json:"errors"`
			Usage          *claudeUsage      `json:"usage"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		p.result = true
		if e.Usage != nil {
			p.emit(Event{Type: EventUsage, Tokens: e.Usage.tokens(), Last: p.last, Model: p.model})
		}
		if !e.IsError {
			p.answer = e.Result
			return
		}
		msg := e.Result
		for _, raw := range e.Errors {
			var s string
			if json.Unmarshal(raw, &s) == nil && s != "" {
				msg = strings.TrimSpace(strings.TrimSpace(msg) + "\n" + s)
			}
		}
		if msg == "" {
			msg = e.Subtype
		}
		if (e.APIErrorStatus != nil && *e.APIErrorStatus == 401) || authFailure.MatchString(msg) {
			p.loginRequired(msg)
			return
		}
		if usageLimit.MatchString(msg) {
			p.limitReached(msg)
		}
		p.failed = msg
	case "error":
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		if authFailure.MatchString(e.Message) {
			p.loginRequired(e.Message)
			return
		}
		p.failed = e.Message
	}
}

func (p *parser) assistantBlock(raw json.RawMessage) {
	var bl struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &bl) != nil {
		return
	}
	switch bl.Type {
	case "text":
		if bl.Text != "" {
			p.emit(Event{Type: EventText, Text: cut(bl.Text, maxEventText)})
		}
	case "thinking":
		if bl.Thinking != "" {
			p.emit(Event{Type: EventThinking, Text: cut(bl.Thinking, maxEventText)})
		}
	case "tool_use", "server_tool_use":
		p.tools[bl.ID] = bl.Name
		p.inputs[bl.ID] = compactJSON(bl.Input)
		p.emit(Event{Type: EventTool, Tool: &Tool{
			ID: bl.ID, Name: bl.Name, Status: "in_progress", Input: cut(compactJSON(bl.Input), maxToolText),
		}})
	}
}

func (p *parser) codex(typ string, b []byte) {
	switch typ {
	case "thread.started":
		var e struct {
			ThreadID string `json:"thread_id"`
		}
		if json.Unmarshal(b, &e) == nil && e.ThreadID != "" {
			p.emit(Event{Type: EventSession, Session: e.ThreadID})
		}
	case "item.started", "item.updated", "item.completed":
		var e struct {
			Item codexItem `json:"item"`
		}
		if json.Unmarshal(b, &e) == nil {
			p.codexItem(e.Item, typ == "item.completed")
		}
	case "turn.completed":
		var e struct {
			Usage *codexUsage `json:"usage"`
		}
		if json.Unmarshal(b, &e) == nil && e.Usage != nil {
			p.counted = true
			p.emit(Event{Type: EventUsage, Tokens: e.Usage.tokens()})
		}
	case "turn.failed":
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		if authFailure.MatchString(e.Error.Message) {
			p.loginRequired(e.Error.Message)
			return
		}
		if codexLimit.MatchString(e.Error.Message) {
			p.limitReached(e.Error.Message)
		}
		p.failed = e.Error.Message
	case "error":
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &e) != nil {
			return
		}
		if authFailure.MatchString(e.Message) {
			p.loginRequired(e.Message)
			return
		}
		p.emit(Event{Type: EventNotice, Text: cut(e.Message, maxToolText)})
	}
}

type codexItem struct {
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Text             string          `json:"text"`
	Message          string          `json:"message"`
	Command          string          `json:"command"`
	AggregatedOutput string          `json:"aggregated_output"`
	ExitCode         *int            `json:"exit_code"`
	Status           string          `json:"status"`
	Query            string          `json:"query"`
	Server           string          `json:"server"`
	Tool             string          `json:"tool"`
	Arguments        json.RawMessage `json:"arguments"`
	Result           json.RawMessage `json:"result"`
	Changes          []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	} `json:"changes"`
}

func (p *parser) codexItem(it codexItem, completed bool) {
	var saved *SavedApp
	var changed *Changed
	tool := func(name, input, output string, failed bool) {
		status := "in_progress"
		if completed {
			status = "completed"
			if failed {
				status = "failed"
			}
		}
		p.emit(Event{Type: EventTool, Tool: &Tool{
			ID: it.ID, Name: name, Status: status, Input: cut(input, maxToolText), Output: cut(output, maxToolText),
			Saved: saved, Changed: changed,
		}})
	}
	switch it.Type {
	case "agent_message":
		if completed && it.Text != "" {
			p.answer = it.Text
			p.emit(Event{Type: EventText, Text: cut(it.Text, maxEventText)})
		}
	case "reasoning":
		if completed && it.Text != "" {
			p.emit(Event{Type: EventThinking, Text: cut(it.Text, maxEventText)})
		}
	case "command_execution":
		tool("shell", it.Command, it.AggregatedOutput, it.Status == "failed" || (it.ExitCode != nil && *it.ExitCode != 0))
	case "file_change":
		paths := make([]string, 0, len(it.Changes))
		for _, c := range it.Changes {
			paths = append(paths, c.Kind+" "+c.Path)
		}
		tool("edit", strings.Join(paths, "\n"), "", it.Status == "failed")
	case "mcp_tool_call":
		input := compactJSON(it.Arguments)
		if input == "null" {
			input = ""
		}
		name := it.Server + "." + it.Tool
		var answer struct {
			Content json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(it.Result, &answer)
		text := contentText(answer.Content)
		ok := completed && it.Status != "failed"
		saved = savedApp(name, input, text, ok)
		changed = changedOf(name, input, text, ok)
		tool(name, input, "", it.Status == "failed")
	case "web_search":
		tool("web_search", it.Query, "", false)
	case "error":
		if completed && !strings.Contains(it.Message, "--dangerously-bypass-hook-trust") {
			p.emit(Event{Type: EventNotice, Text: cut(it.Message, maxToolText)})
		}
	}
}

var codexLimit = regexp.MustCompile(`(?i)usage limit|you've hit your|rate limit reached`)

func contentTextOf(blocks []json.RawMessage) string {
	var out []string
	for _, raw := range blocks {
		var bl struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &bl) == nil && bl.Type == "text" {
			out = append(out, bl.Text)
		}
	}
	return strings.Join(out, "\n")
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var out []string
	for _, bl := range blocks {
		if bl.Type == "text" {
			out = append(out, bl.Text)
		}
	}
	return strings.Join(out, "\n")
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

func unixTime(sec *int64) *time.Time {
	if sec == nil || *sec <= 0 {
		return nil
	}
	t := time.Unix(*sec, 0).UTC()
	return &t
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const mark = "…"
	s = s[:n-len(mark)]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + mark
}

var saveTools = map[string]bool{"create_app": true, "update_app": true}

func savedApp(name, input, answer string, ok bool) *SavedApp {
	if !ok {
		return nil
	}
	tool, found := taskTool(name, input)
	if !found || !saveTools[tool] {
		return nil
	}
	var app struct {
		ID        int64  `json:"id"`
		SpaceID   int64  `json:"space_id"`
		CreatedAt string `json:"created_at"`
	}
	if json.Unmarshal([]byte(answer), &app) != nil || app.ID < 1 || app.SpaceID < 1 {
		return nil
	}
	return &SavedApp{Space: app.SpaceID, App: app.ID, CreatedAt: app.CreatedAt}
}

type claudeUsage struct {
	Input      int64  `json:"input_tokens"`
	Output     int64  `json:"output_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
}

func (u claudeUsage) tokens() *Tokens {
	return &Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
}

func (u claudeUsage) call() *Tokens {
	return callTokens(u.Input, u.CacheRead, u.CacheWrite)
}

func callTokens(input int64, read, write *int64) *Tokens {
	if input < 0 || negativeCount(read) || negativeCount(write) || input+countValue(read)+countValue(write) == 0 {
		return nil
	}
	return &Tokens{Input: input, CacheRead: positiveCount(read), CacheWrite: positiveCount(write)}
}

func countValue(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

func negativeCount(n *int64) bool { return n != nil && *n < 0 }

func positiveCount(n *int64) *int64 {
	if n == nil || *n <= 0 {
		return nil
	}
	return n
}

type codexUsage struct {
	Input      int64  `json:"input_tokens"`
	Output     int64  `json:"output_tokens"`
	CacheRead  *int64 `json:"cached_input_tokens"`
	CacheWrite *int64 `json:"cache_write_input_tokens"`
}

func (u codexUsage) tokens() *Tokens {
	return &Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
}
