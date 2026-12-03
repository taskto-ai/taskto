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
	"sync"
)

const protocolVersion = 1
const maxMessage = 4 << 20

var ErrAuthRequired = errors.New("OpenCode needs you to sign in")
var ErrApprovalBypass = errors.New("OpenCode ran a tool that changes something without the owner's approval, so the turn was stopped")

var errTooManyTools = errors.New("OpenCode used more tool calls than the worker can check")
var errTooManyUpdates = errors.New("OpenCode sent too many messages while an answer was pending")

var mutatingKinds = []string{"execute", "edit", "delete", "move", "fetch"}

const (
	maxToolIDs   = 4096
	maxToolIDLen = 256
	maxQueued    = 16 << 20
)

var sessionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Turn struct {
	Directory string
	Session   string
	Model     string
	Prompt    string
	MCP       []MCPServer
	Enforce   bool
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
	Kind      string          `json:"kind"`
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

type incoming struct {
	line []byte
	err  error
	end  bool
}

type feed struct {
	mu     sync.Mutex
	ready  *sync.Cond
	items  []incoming
	queued int
}

func newFeed(stdout io.Reader) *feed {
	f := &feed{}
	f.ready = sync.NewCond(&f.mu)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 16<<10), maxMessage)
	go func() {
		for scanner.Scan() {
			line := bytes.Clone(scanner.Bytes())
			if !f.push(incoming{line: line}) {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			f.push(incoming{err: err})
			return
		}
		f.push(incoming{end: true})
	}()
	return f
}

func (f *feed) push(in incoming) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued += len(in.line)
	if f.queued > maxQueued {
		f.items = append(f.items, incoming{err: errTooManyUpdates})
		f.ready.Broadcast()
		return false
	}
	f.items = append(f.items, in)
	f.ready.Broadcast()
	return true
}

func (f *feed) pop() incoming {
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(f.items) == 0 {
		f.ready.Wait()
	}
	in := f.items[0]
	f.items = f.items[1:]
	f.queued -= len(in.line)
	return in
}

func (f *feed) waiting() []incoming {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.items)
}

type decision struct {
	allowed bool
	kind    string
}

type exchange struct {
	in      *feed
	out     *json.Encoder
	handler Handler
	nextID  int
	session string

	enforce   bool
	kinds     map[string]string
	decisions map[string]decision
}

func Run(stdout io.Reader, stdin io.Writer, turn Turn, handler Handler) (Result, error) {
	x := exchange{
		in: newFeed(stdout), out: json.NewEncoder(stdin), handler: handler,
		enforce: turn.Enforce, kinds: map[string]string{}, decisions: map[string]decision{},
	}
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
	for {
		in := x.in.pop()
		if in.err != nil {
			if errors.Is(in.err, errTooManyUpdates) {
				return in.err
			}
			return fmt.Errorf("read OpenCode ACP message: %w", in.err)
		}
		if in.end {
			return io.ErrUnexpectedEOF
		}
		var msg message
		if err := json.Unmarshal(in.line, &msg); err != nil || msg.Version != "2.0" {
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
}

func (x *exchange) handle(msg message, prompting bool) error {
	if len(msg.ID) == 0 {
		if prompting && msg.Method == "session/update" {
			var params struct {
				Session string `json:"sessionId"`
				Update  Update `json:"update"`
			}
			if json.Unmarshal(msg.Params, &params) == nil && params.Session == x.session {
				if err := x.check(params.Update.ToolCall); err != nil {
					return err
				}
				if x.handler.Update != nil {
					x.handler.Update(params.Update)
				}
			}
		}
		return nil
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": msg.ID}
	if msg.Method == "session/request_permission" {
		outcome, tool, granted := x.permission(msg.Params, prompting)
		if granted && x.ranAlready(tool.ID) {
			return ErrApprovalBypass
		}
		x.record(tool.ID, granted)
		reply["result"] = map[string]any{"outcome": outcome}
	} else {
		reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
	}
	if err := x.out.Encode(reply); err != nil {
		return fmt.Errorf("write OpenCode ACP reply: %w", err)
	}
	return nil
}

func (x *exchange) check(call ToolCall) error {
	if !x.enforce || call.ID == "" {
		return nil
	}
	if len(call.ID) > maxToolIDLen {
		return errTooManyTools
	}
	if _, known := x.kinds[call.ID]; !known && len(x.kinds) >= maxToolIDs {
		return errTooManyTools
	}
	if call.Kind != "" {
		x.kinds[call.ID] = call.Kind
	} else if _, known := x.kinds[call.ID]; !known {
		x.kinds[call.ID] = ""
	}
	if call.Status != "completed" && call.Status != "failed" {
		return nil
	}
	kind := x.kinds[call.ID]
	d := x.decisions[call.ID]
	delete(x.decisions, call.ID)
	if call.Status == "failed" || !slices.Contains(mutatingKinds, kind) {
		return nil
	}
	if !d.allowed || (d.kind != "" && d.kind != kind) {
		return ErrApprovalBypass
	}
	return nil
}

func (x *exchange) record(id string, granted bool) {
	if !x.enforce || id == "" {
		return
	}
	d, seen := x.decisions[id]
	x.decisions[id] = decision{allowed: granted && (!seen || d.allowed), kind: x.kinds[id]}
}

func (x *exchange) ranAlready(id string) bool {
	if !x.enforce {
		return false
	}
	kind := x.kinds[id]
	for _, in := range x.in.waiting() {
		var msg message
		if json.Unmarshal(in.line, &msg) != nil || msg.Method != "session/update" || len(msg.ID) != 0 {
			continue
		}
		var params struct {
			Session string `json:"sessionId"`
			Update  Update `json:"update"`
		}
		if json.Unmarshal(msg.Params, &params) != nil || params.Session != x.session || params.Update.ID != id {
			continue
		}
		if params.Update.ToolCall.Kind != "" {
			kind = params.Update.ToolCall.Kind
		}
		if params.Update.Status == "completed" && slices.Contains(mutatingKinds, kind) {
			return true
		}
	}
	return false
}

func (x *exchange) permission(raw json.RawMessage, prompting bool) (outcome map[string]string, tool ToolCall, granted bool) {
	outcome = map[string]string{"outcome": "cancelled"}
	var request struct {
		Session string   `json:"sessionId"`
		Tool    ToolCall `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if !prompting || json.Unmarshal(raw, &request) != nil || request.Session != x.session || request.Tool.ID == "" {
		return outcome, ToolCall{}, false
	}
	tool = request.Tool
	allow, reject := "", ""
	seen := make(map[string]bool, len(request.Options))
	for _, option := range request.Options {
		if option.ID == "" || seen[option.ID] {
			return outcome, tool, false
		}
		seen[option.ID] = true
		switch option.Kind {
		case "allow_once":
			if allow != "" {
				return outcome, tool, false
			}
			allow = option.ID
		case "reject_once":
			if reject != "" {
				return outcome, tool, false
			}
			reject = option.ID
		}
	}
	choice := reject
	if allow != "" && x.handler.Allow != nil && x.handler.Allow(tool) {
		choice = allow
	}
	if choice != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": choice}
	}
	return outcome, tool, allow != "" && choice == allow
}
