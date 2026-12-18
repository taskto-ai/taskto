package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"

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
	update := openCodeUpdates{emit: emit, tools: make(map[string]Tool)}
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

type openCodeUpdates struct {
	emit   func(Event)
	answer string
	tools  map[string]Tool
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
			if remaining := maxEventText - len(a.answer); remaining >= len("…") {
				a.answer += cut(text, remaining)
			}
		}
		a.emit(Event{Type: typ, Text: text})
	case "tool_call", "tool_call_update":
		a.tool(up.ToolCall)
	}
}

func (a *openCodeUpdates) permissionDetails(call opencodeacp.ToolCall) (name, input string) {
	cached := a.tools[call.ID]
	name, input = cached.Name, cached.Input
	if call.Title != "" {
		name = call.Title
	}
	if call.RawInput != nil {
		input = describeInput(call.RawInput)
	}
	return name, input
}

func (a *openCodeUpdates) tool(up opencodeacp.ToolCall) {
	if up.ID == "" || len(up.ID) > 256 {
		return
	}
	tool, exists := a.tools[up.ID]
	if !exists && len(a.tools) >= 1024 {
		return
	}
	tool.ID = up.ID
	if up.Title != "" {
		tool.Name = cut(up.Title, 200)
	}
	if up.RawInput != nil {
		tool.Input = cut(describeInput(up.RawInput), maxToolText)
	}
	switch up.Status {
	case "":
		if tool.Status == "" {
			tool.Status = "in_progress"
		}
	case "pending", "in_progress":
		tool.Status = "in_progress"
	case "completed", "failed":
		tool.Status = up.Status
	default:
		return
	}
	if up.RawOutput != nil {
		tool.Output = cut(contentText(up.RawOutput), maxToolText)
	}
	a.tools[up.ID] = tool
	a.emit(Event{Type: EventTool, Tool: &tool})
}

func nonNegativeCount(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	return n
}
