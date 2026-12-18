package cliworker

import (
	"bufio"
	"encoding/json"
	"io"
	"strconv"
)

type agyEvent struct {
	Event   string `json:"event"`
	Session string `json:"conversation_id"`
	Init    *struct {
		CWD   string   `json:"cwd"`
		Tools []string `json:"tools"`
		Mode  string   `json:"permission_mode"`
		Model string   `json:"model"`
	} `json:"init"`
	Step   *agyStep   `json:"step_update"`
	Result *agyResult `json:"result"`
}

type agyStep struct {
	Session  string          `json:"conversation_id"`
	Index    *int64          `json:"step_index"`
	State    string          `json:"state"`
	Kind     string          `json:"step_type"`
	Tool     string          `json:"tool_name"`
	Delta    string          `json:"text_delta"`
	Duration float64         `json:"duration_seconds"`
	Usage    json.RawMessage `json:"usage"`
	ToolInfo *struct {
		Name       string          `json:"name"`
		Parameters json.RawMessage `json:"parameters"`
		Output     json.RawMessage `json:"output"`
		Error      json.RawMessage `json:"error"`
	} `json:"tool_info"`
	Subagent json.RawMessage `json:"subagent_info"`
}

type agyResult struct {
	Session  string  `json:"conversation_id"`
	Status   string  `json:"status"`
	Response *string `json:"response"`
	Error    string  `json:"error"`
	Duration float64 `json:"duration_seconds"`
	Turns    int     `json:"num_turns"`
	Usage    *struct {
		Input     *int64 `json:"input_tokens"`
		Output    *int64 `json:"output_tokens"`
		Thinking  *int64 `json:"thinking_tokens"`
		CacheRead *int64 `json:"cache_read_tokens"`
		Total     *int64 `json:"total_tokens"`
	} `json:"usage"`
}

func (s agyStep) event() (Event, error) {
	if s.Index == nil || *s.Index < 0 || (s.State != "DONE" && s.State != "ACTIVE") || s.Duration < 0 {
		return Event{}, errAntigravity
	}
	switch s.Kind {
	case "user_input", "checkpoint":
		return Event{}, nil
	case "agent_response":
		if len(s.Delta) > maxEventText {
			return Event{}, errAntigravity
		}
		if s.Delta == "" {
			return Event{}, nil
		}
		return Event{Type: EventText, Text: s.Delta}, nil
	case "tool":
		if !toolNamePattern.MatchString(s.Tool) || (s.ToolInfo != nil && s.ToolInfo.Name != s.Tool) {
			return Event{}, errAntigravity
		}
		status := "in_progress"
		if s.State == "DONE" {
			status = "completed"
			if s.ToolInfo != nil && s.ToolInfo.Error != nil {
				status = "failed"
			}
		}
		return Event{Type: EventTool, Tool: &Tool{ID: strconv.FormatInt(*s.Index, 10), Name: s.Tool, Status: status}}, nil
	default:
		return Event{}, errAntigravity
	}
}

func (r agyResult) tokens() (*Tokens, error) {
	u := r.Usage
	if u == nil || u.Input == nil || u.Output == nil || u.CacheRead == nil || u.Thinking == nil || u.Total == nil ||
		*u.Input < 0 || *u.Input > maxTokenCount || *u.Output < 0 || *u.Output > maxTokenCount ||
		*u.CacheRead < 0 || *u.CacheRead > *u.Input || *u.Thinking < 0 || *u.Thinking > *u.Output ||
		*u.Total != *u.Input+*u.Output {
		return nil, errAntigravity
	}
	return &Tokens{Input: *u.Input, Output: *u.Output, CacheRead: Count(*u.CacheRead)}, nil
}

func (t AntigravityTurn) Read(stdout io.Reader, exit int) ([]Event, error) {
	if t.Home == "" || t.directory == "" {
		return nil, errAntigravity
	}
	input := &io.LimitedReader{R: stdout, N: NodeMaxTurnText + 1}
	lines := bufio.NewScanner(input)
	lines.Buffer(nil, NodeMaxEventsReply)
	var events []Event
	var result *agyResult
	var session string
	var prompt *int64
	for n := 0; lines.Scan(); n++ {
		var e agyEvent
		if result != nil || n >= NodeMaxTurnEvents-2 || decodeStrictBytes(lines.Bytes(), &e) != nil {
			return nil, errAntigravity
		}
		switch e.Event {
		case "init":
			if n != 0 || e.Init == nil || e.Step != nil || e.Result != nil ||
				!sessionPattern.MatchString(e.Session) || e.Session[0] == '-' || t.session != "" && t.session != e.Session ||
				e.Init.Mode != "request-review" || e.Init.Model != "" && e.Init.Model != t.model || e.Init.CWD != t.directory || e.Init.Tools == nil {
				return nil, errAntigravity
			}
			session = e.Session
			events = append(events, Event{Type: EventSession, Session: session})
		case "step_update":
			if session == "" || e.Session != "" || e.Init != nil || e.Result != nil || e.Step == nil || e.Step.Session != session {
				return nil, errAntigravity
			}
			step, err := e.Step.event()
			if err != nil {
				return nil, err
			}
			if e.Step.Kind == "user_input" {
				if prompt != nil && *prompt != *e.Step.Index {
					return nil, errAntigravity
				}
				prompt = e.Step.Index
			}
			if step.Type != "" {
				events = append(events, step)
			}
		case "result":
			if session == "" || e.Session != "" || e.Init != nil || e.Step != nil || e.Result == nil || e.Result.Session != session {
				return nil, errAntigravity
			}
			result = e.Result
		default:
			return nil, errAntigravity
		}
	}
	if lines.Err() != nil || input.N == 0 || result == nil {
		return nil, errAntigravity
	}
	switch result.Status {
	case "CANCELED", "INTERRUPTED":
		return []Event{{Type: EventDone, Status: StatusStopped}}, nil
	case "SUCCESS":
		if exit != 0 || result.Error != "" || result.Response == nil || len(*result.Response) > maxEventText ||
			result.Duration < 0 || result.Turns < 1 || t.session == "" && result.Turns != 1 {
			return nil, errAntigravity
		}
	default:
		return nil, errAntigravity
	}
	tokens, err := result.tokens()
	if err != nil {
		return nil, err
	}
	if t.session == "" {
		events = append(events, Event{Type: EventUsage, Tokens: tokens})
	}
	return append(events, Event{Type: EventDone, Status: StatusOK, Text: *result.Response}), nil
}
