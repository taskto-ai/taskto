package cliworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

type streamQuestion struct {
	Type    string `json:"type"`
	ID      string `json:"request_id"`
	Request struct {
		Subtype string          `json:"subtype"`
		Tool    string          `json:"tool_name"`
		Input   json.RawMessage `json:"input"`
		UseID   string          `json:"tool_use_id,omitempty"`
	} `json:"request"`
}

var errStream = errors.New("the CLI exchange failed")

func (w *Worker) streamApproval(ctx context.Context, t *Turn, line []byte, out *json.Encoder, record func(string) error) error {
	var q streamQuestion
	if decodeStrictBytes(line, &q) != nil || q.Type != "control_request" || !sessionPattern.MatchString(q.ID) {
		return errStream
	}
	r := q.Request
	if r.Subtype != "can_use_tool" || r.Tool == "" || len(r.Tool) > 200 || len(r.Input) == 0 || r.Input[0] != '{' || len(r.Input) > maxPermissionInput {
		return errStream
	}
	kind := hookActionKind(r.Tool)
	allow := false
	if !w.node.refuses(r.Tool, r.Input, t.dir) {
		if record("ask-"+string(kind)) != nil {
			return errStream
		}
		allow, _ = w.askContext(ctx, t, r.Tool, string(r.Input), kind)
	}
	answer := map[string]any{"behavior": "deny", "message": "Permission denied"}
	action := "permission-denied"
	if allow {
		answer = map[string]any{"behavior": "allow", "updatedInput": r.Input}
		action = "permission-allowed"
	}
	if record(action) != nil || ctx.Err() != nil || t.isStopping() {
		return errStream
	}
	return out.Encode(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": q.ID, "response": answer}})
}

func (w *Worker) claudeStream(ctx context.Context, t *Turn, send io.Writer, receive io.Reader, record func(string) error) (string, error) {
	out := json.NewEncoder(send)
	if ctx.Err() != nil || t.isStopping() {
		return "", errStream
	}
	if err := out.Encode(map[string]any{"type": "user", "message": map[string]string{"role": "user", "content": t.spec.Prompt}}); err != nil {
		return "", errStream
	}
	p := newParser(Claude, t.emit)
	scan := bufio.NewScanner(io.LimitReader(receive, NodeMaxTurnText*2))
	scan.Buffer(nil, NodeMaxEventsReply)
	seen := map[string]bool{}
	for scan.Scan() {
		line := scan.Bytes()
		var frame struct {
			Type    string `json:"type"`
			ID      string `json:"request_id"`
			Session string `json:"session_id"`
			Subtype string `json:"subtype"`
			IsError bool   `json:"is_error"`
		}
		if json.Unmarshal(line, &frame) != nil || frame.Type == "" || frame.Session != "" && frame.Session != t.spec.Session {
			return "", errStream
		}
		switch frame.Type {
		case "control_request":
			if seen[frame.ID] || len(seen) >= NodeMaxListed || w.streamApproval(ctx, t, line, out, record) != nil {
				return "", errStream
			}
			seen[frame.ID] = true
		case "result":
			p.line(line)
			if frame.IsError || !p.result || p.login || p.failed != "" || frame.Subtype != "success" || frame.Session != t.spec.Session {
				return "", errStream
			}
			return cut(p.answer, maxEventText), nil
		default:
			if strings.HasPrefix(frame.Type, "control_") {
				return "", errStream
			}
			p.line(line)
		}
	}
	return "", errStream
}
