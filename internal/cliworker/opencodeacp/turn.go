package opencodeacp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
)

const protocolVersion = 1
const maxMessage = 4 << 20

var ErrAuthRequired = errors.New("OpenCode needs you to sign in")
var sessionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Turn struct {
	Directory string
	Session   string
	Model     string
	Prompt    string
	MCP       []MCPServer
}

type MCPServer struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Headers []Header `json:"headers"`
}

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ToolCall struct {
	ID        string          `json:"toolCallId"`
	Title     string          `json:"title"`
	Status    string          `json:"status"`
	RawInput  json.RawMessage `json:"rawInput"`
	RawOutput json.RawMessage `json:"rawOutput"`
}

type Update struct {
	Kind    string          `json:"sessionUpdate"`
	Content json.RawMessage `json:"content"`
	ToolCall
}

type Result struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		Input  int64 `json:"inputTokens"`
		Output int64 `json:"outputTokens"`
	} `json:"usage"`
}

type Handler struct {
	Session func(string)
	Update  func(Update)
	Allow   func(ToolCall) bool
}

type rpcError struct {
	Code int `json:"code"`
}

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type exchange struct {
	in      *bufio.Scanner
	out     *json.Encoder
	handler Handler
	nextID  int
	session string
}

func Run(stdout io.Reader, stdin io.Writer, turn Turn, handler Handler) (Result, error) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 16<<10), maxMessage)
	x := exchange{in: scanner, out: json.NewEncoder(stdin), handler: handler}
	var init struct {
		Version int `json:"protocolVersion"`
	}
	if err := x.call("initialize", map[string]any{"protocolVersion": protocolVersion, "clientCapabilities": map[string]any{}}, &init); err != nil {
		return Result{}, err
	}
	if init.Version != protocolVersion {
		return Result{}, errors.New("OpenCode returned an unsupported ACP version")
	}

	servers := slices.Clone(turn.MCP)
	if servers == nil {
		servers = []MCPServer{}
	}
	for i := range servers {
		if servers[i].Headers == nil {
			servers[i].Headers = []Header{}
		}
	}
	params := map[string]any{"cwd": turn.Directory, "mcpServers": servers}
	if turn.Session == "" {
		var created struct {
			Session string `json:"sessionId"`
		}
		if err := x.call("session/new", params, &created); err != nil {
			return Result{}, err
		}
		if !sessionID.MatchString(created.Session) {
			return Result{}, errors.New("OpenCode returned an invalid session ID")
		}
		x.session = created.Session
	} else {
		if !sessionID.MatchString(turn.Session) {
			return Result{}, errors.New("invalid OpenCode session ID")
		}
		params["sessionId"] = turn.Session
		if err := x.call("session/resume", params, nil); err != nil {
			return Result{}, err
		}
		x.session = turn.Session
	}
	if x.handler.Session != nil {
		x.handler.Session(x.session)
	}
	if turn.Model != "" && turn.Model != "default" {
		if err := x.call("session/set_config_option", map[string]string{
			"sessionId": x.session, "configId": "model", "value": turn.Model,
		}, nil); err != nil {
			return Result{}, err
		}
	}
	var result Result
	err := x.call("session/prompt", map[string]any{
		"sessionId": x.session,
		"prompt":    []map[string]string{{"type": "text", "text": turn.Prompt}},
	}, &result)
	if err == nil && result.StopReason == "" {
		err = errors.New("OpenCode returned no prompt stop reason")
	}
	return result, err
}

func (x *exchange) call(method string, params any, result any) error {
	x.nextID++
	requestID := strconv.Itoa(x.nextID)
	if err := x.out.Encode(map[string]any{"jsonrpc": "2.0", "id": x.nextID, "method": method, "params": params}); err != nil {
		return fmt.Errorf("write OpenCode ACP request: %w", err)
	}
	for x.in.Scan() {
		var msg message
		if err := json.Unmarshal(x.in.Bytes(), &msg); err != nil || msg.Version != "2.0" {
			return errors.New("invalid OpenCode ACP message")
		}
		if msg.Method != "" {
			if err := x.handle(msg, method == "session/prompt"); err != nil {
				return err
			}
			continue
		}
		if string(msg.ID) != requestID {
			return errors.New("unexpected OpenCode ACP response ID")
		}
		if msg.Error != nil {
			if msg.Error.Code == -32000 {
				return ErrAuthRequired
			}
			return fmt.Errorf("OpenCode ACP %s failed (code %d)", method, msg.Error.Code)
		}
		if len(msg.Result) == 0 || bytes.Equal(msg.Result, []byte("null")) {
			return errors.New("OpenCode returned an empty ACP result")
		}
		if result != nil && json.Unmarshal(msg.Result, result) != nil {
			return errors.New("invalid OpenCode ACP result")
		}
		return nil
	}
	if err := x.in.Err(); err != nil {
		return fmt.Errorf("read OpenCode ACP message: %w", err)
	}
	return io.ErrUnexpectedEOF
}

func (x *exchange) handle(msg message, prompting bool) error {
	if len(msg.ID) == 0 {
		if prompting && msg.Method == "session/update" && x.handler.Update != nil {
			var params struct {
				Session string `json:"sessionId"`
				Update  Update `json:"update"`
			}
			if json.Unmarshal(msg.Params, &params) == nil && params.Session == x.session {
				x.handler.Update(params.Update)
			}
		}
		return nil
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
	if msg.Method == "session/request_permission" {
		reply["result"] = map[string]any{"outcome": x.permission(msg.Params, prompting)}
	} else {
		reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
	}
	if err := x.out.Encode(reply); err != nil {
		return fmt.Errorf("write OpenCode ACP reply: %w", err)
	}
	return nil
}

func (x *exchange) permission(raw json.RawMessage, prompting bool) map[string]string {
	outcome := map[string]string{"outcome": "cancelled"}
	var request struct {
		Session string   `json:"sessionId"`
		Tool    ToolCall `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if !prompting || json.Unmarshal(raw, &request) != nil || request.Session != x.session || request.Tool.ID == "" {
		return outcome
	}
	allow, reject := "", ""
	seen := make(map[string]bool, len(request.Options))
	for _, option := range request.Options {
		if option.ID == "" || seen[option.ID] {
			return outcome
		}
		seen[option.ID] = true
		switch option.Kind {
		case "allow_once":
			if allow != "" {
				return outcome
			}
			allow = option.ID
		case "reject_once":
			if reject != "" {
				return outcome
			}
			reject = option.ID
		}
	}
	choice := reject
	if allow != "" && x.handler.Allow != nil && x.handler.Allow(request.Tool) {
		choice = allow
	}
	if choice != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": choice}
	}
	return outcome
}
