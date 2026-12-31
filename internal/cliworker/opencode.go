package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"

	"taskto.ai/taskto/internal/cliworker/opencodeacp"
)

const openCodeStoppedText = "OpenCode used a tool without the owner's recorded approval, so the turn was stopped"

func (w *Worker) exchangeOpenCode(ctx context.Context, t *Turn, spec TurnSpec, stdout io.Reader, stdin io.WriteCloser, header []byte, emit func(Event), onBypass func()) Event {
	stopClosing := context.AfterFunc(ctx, func() { _ = stdin.Close() })
	defer stopClosing()
	if _, err := stdin.Write(header); err != nil {
		return Event{Status: StatusFailed, Text: "OpenCode's worker initialization failed"}
	}
	turn := opencodeacp.Turn{
		Directory:      w.cfg.Layout.Home(t.acct.home).Conversation(spec.Conversation),
		Model:          spec.Model,
		Prompt:         spec.Prompt,
		CheckApprovals: spec.Permissions != AllowAll,
	}
	if spec.Resume {
		turn.Session = spec.Session
	}
	if spec.Tools != nil {
		turn.MCP = []opencodeacp.MCPServer{{
			Type: "http", Name: toolsServer, URL: spec.Tools.URL,
			Headers: []opencodeacp.Header{{Name: "Authorization", Value: "Bearer " + spec.Tools.Token}},
		}}
	}
	update := openCodeUpdates{emit: emit, calls: make(map[string]openCodeCall)}
	result, err := opencodeacp.Run(ctx, stdout, stdin, turn, opencodeacp.Handler{
		Session: func(id string) { emit(Event{Type: EventSession, Session: id}) },
		Update:  update.handle,
		Ask: func(tool opencodeacp.ToolCall) func(context.Context) bool {
			name, input := update.permissionDetails(tool)
			kind := acpActionKind(tool.ToolKind)
			return func(asks context.Context) bool {
				if spec.Permissions == AllowAll {
					return asks.Err() == nil
				}
				allowed, _ := w.askContext(asks, t, name, input, kind)
				return allowed
			}
		},
	})
	switch {
	case errors.Is(err, opencodeacp.ErrApprovalBypass):
		slog.Warn("cliworker: an OpenCode turn was stopped by the approval watch", "turn", spec.ID, "reason", err.Error())
		onBypass()
		return Event{Status: StatusFailed, Text: openCodeStoppedText}
	case errors.Is(err, opencodeacp.ErrAuthRequired):
		emit(Event{Type: EventLoginRequired, Text: err.Error()})
		return Event{Status: StatusLoginRequired, Text: err.Error()}
	case err != nil:
		return Event{Status: StatusFailed, Text: cut(err.Error(), maxEventText)}
	case result.StopReason == "cancelled":
		return Event{Status: StatusStopped, Text: "OpenCode cancelled the turn"}
	case result.StopReason != "end_turn":
		return Event{Status: StatusFailed, Text: "OpenCode stopped before completing the turn"}
	}
	if u := result.Usage; u != nil && u.Input >= 0 && u.Output >= 0 {
		emit(Event{Type: EventUsage, Tokens: &Tokens{Input: u.Input, Output: u.Output, CacheRead: nonNegativeCount(u.CacheRead), CacheWrite: nonNegativeCount(u.CacheWrite)}})
	}
	return Event{Status: StatusOK, Text: update.answer}
}

type openCodeCall struct {
	Tool
	rawName string
	args    string
}

type openCodeUpdates struct {
	emit    func(Event)
	answer  string
	message string
	calls   map[string]openCodeCall
}

func (a *openCodeUpdates) handle(up opencodeacp.Update) {
	switch up.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var chunk struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(up.Content, &chunk) != nil || chunk.Type != "text" || chunk.Text == "" {
			return
		}
		text := cut(chunk.Text, maxEventText)
		typ := EventThinking
		if up.Kind == "agent_message_chunk" {
			typ = EventText
			a.say(up.MessageID, text)
		}
		a.emit(Event{Type: typ, Text: text})
	case "tool_call", "tool_call_update":
		a.tool(up.ToolCall, up.Content)
	}
}

func (a *openCodeUpdates) say(message, text string) {
	if message != a.message && a.answer != "" && !strings.HasSuffix(a.answer, "\n") {
		text = "\n\n" + text
	}
	a.message = message
	if remaining := maxEventText - len(a.answer); remaining >= len("…") {
		a.answer += cut(text, remaining)
	}
}

func openCodeToolName(name string) string {
	if tool, found := strings.CutPrefix(name, toolsServer+"_"); found && !strings.HasPrefix(tool, "_") {
		return toolsServer + "__" + tool
	}
	return name
}

func (c *openCodeCall) name(up opencodeacp.ToolCall) {
	switch {
	case up.Name != "":
		if c.rawName != "" && c.rawName != up.Name {
			c.args, c.Input = "", ""
		}
		c.rawName = cut(up.Name, 200)
		c.Name = cut(openCodeToolName(up.Name), 200)
	case up.ToolKind != "" && c.rawName == "":
		c.Name = cut(up.ToolKind, 200)
	}
}

func (c *openCodeCall) ended() bool { return c.Status == "completed" || c.Status == "failed" }

func (a *openCodeUpdates) permissionDetails(up opencodeacp.ToolCall) (name, input string) {
	call := a.calls[up.ID]
	call.name(up)
	name = call.rawName
	if name == "" {
		name = call.Name
		if _, ours := taskTool(openCodeToolName(name), ""); ours {
			name = string(ActionOther)
		}
	}
	raw := up.RawInput
	if raw == nil && call.args != "" {
		raw = json.RawMessage(call.args)
	}
	if raw == nil {
		return name, call.Input
	}
	if acpActionKind(up.ToolKind) == ActionCommand {
		return name, describeInput(raw)
	}
	return name, string(raw)
}

func openCodeOutput(content, raw json.RawMessage) string {
	var parts []struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return contentText(raw)
	}
	blocks := make([]json.RawMessage, 0, len(parts))
	for _, part := range parts {
		blocks = append(blocks, part.Content)
	}
	if text := contentTextOf(blocks); text != "" {
		return text
	}
	return contentText(raw)
}

func (a *openCodeUpdates) tool(up opencodeacp.ToolCall, content json.RawMessage) {
	if up.ID == "" || len(up.ID) > 256 {
		return
	}
	call, exists := a.calls[up.ID]
	if !exists && len(a.calls) >= 1024 {
		return
	}
	call.ID = up.ID
	call.name(up)
	if up.Status != "" && up.Status != call.Status && call.ended() {
		call.Output, call.Saved, call.Changed = "", nil, nil
	}
	if up.RawInput != nil {
		if _, ours := taskTool(call.Name, ""); ours || acpActionKind(up.ToolKind) == ActionCommand {
			call.args = string(up.RawInput)
		}
		call.Input = cut(describeInput(up.RawInput), maxToolText)
	}
	switch up.Status {
	case "":
		if call.Status == "" {
			call.Status = "in_progress"
		}
	case "pending", "in_progress":
		call.Status = "in_progress"
	case "completed", "failed":
		call.Status = up.Status
	default:
		return
	}
	if output := openCodeOutput(content, up.RawOutput); output != "" {
		ok := call.Status == "completed"
		call.Output = cut(output, maxToolText)
		call.Saved = savedApp(call.Name, call.args, output, ok)
		call.Changed = changedOf(call.Name, call.args, output, ok)
	}
	if call.ended() {
		call.args = ""
	}
	a.calls[up.ID] = call
	tool := call.Tool
	a.emit(Event{Type: EventTool, Tool: &tool})
}

func nonNegativeCount(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	return n
}
