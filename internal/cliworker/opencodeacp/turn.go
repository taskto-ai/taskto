package opencodeacp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"sync/atomic"
)

const protocolVersion = 1
const maxMessage = 4 << 20

var ErrAuthRequired = errors.New("OpenCode needs you to sign in")
var sessionID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Turn struct {
	Directory      string
	Session        string
	Model          string
	Prompt         string
	MCP            []MCPServer
	CheckApprovals bool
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
	Name      string          `json:"name"`
	Title     string          `json:"title"`
	Status    string          `json:"status"`
	ToolKind  string          `json:"kind"`
	RawInput  json.RawMessage `json:"rawInput"`
	RawOutput json.RawMessage `json:"rawOutput"`
}

type Update struct {
	Kind      string          `json:"sessionUpdate"`
	MessageID string          `json:"messageId"`
	Content   json.RawMessage `json:"content"`
	ToolCall
}

type Result struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		Input      int64  `json:"inputTokens"`
		Output     int64  `json:"outputTokens"`
		CacheRead  *int64 `json:"cachedReadTokens"`
		CacheWrite *int64 `json:"cachedWriteTokens"`
	} `json:"usage"`
}

type Handler struct {
	Session func(string)
	Update  func(Update)
	Ask     func(ToolCall) func(context.Context) bool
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

type answer struct {
	seq     int
	allowed bool
	id      json.RawMessage
	allow   string
	reject  string
}

type event struct {
	line   []byte
	end    int64
	err    error
	answer *answer
}

type exchange struct {
	in       *bufio.Scanner
	out      *json.Encoder
	handler  Handler
	nextID   int
	session  string
	watch    *watch
	received atomic.Int64
	consumed int64
	events   chan event
	stop     chan struct{}
	asks     context.Context
}

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func newExchange(stdout io.Reader, stdin io.Writer, handler Handler) *exchange {
	x := &exchange{out: json.NewEncoder(stdin), handler: handler}
	scanner := bufio.NewScanner(countingReader{r: stdout, n: &x.received})
	scanner.Buffer(make([]byte, 16<<10), maxMessage)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		advance, token, err := bufio.ScanLines(data, atEOF)
		x.consumed += int64(advance)
		return advance, token, err
	})
	x.in = scanner
	return x
}

func Run(ctx context.Context, stdout io.Reader, stdin io.Writer, turn Turn, handler Handler) (Result, error) {
	x := newExchange(stdout, stdin, handler)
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
	if turn.Model != "" && turn.Model != "default" {
		if err := x.call("session/set_config_option", map[string]string{
			"sessionId": x.session, "configId": "model", "value": turn.Model,
		}, nil); err != nil {
			return Result{}, err
		}
	}
	return x.prompt(ctx, turn)
}

func (x *exchange) send(method string, params any) (string, error) {
	x.nextID++
	if err := x.out.Encode(map[string]any{"jsonrpc": "2.0", "id": x.nextID, "method": method, "params": params}); err != nil {
		return "", fmt.Errorf("write OpenCode ACP request: %w", err)
	}
	return strconv.Itoa(x.nextID), nil
}

func (x *exchange) call(method string, params any, result any) error {
	requestID, err := x.send(method, params)
	if err != nil {
		return err
	}
	for x.in.Scan() {
		var msg message
		if err := json.Unmarshal(x.in.Bytes(), &msg); err != nil || msg.Version != "2.0" {
			return errors.New("invalid OpenCode ACP message")
		}
		if msg.Method == "" {
			return x.response(msg, requestID, method, result)
		}
		if len(msg.ID) != 0 {
			if err := x.refuse(msg); err != nil {
				return err
			}
		}
	}
	if err := x.in.Err(); err != nil {
		return fmt.Errorf("read OpenCode ACP message: %w", err)
	}
	return io.ErrUnexpectedEOF
}

func (x *exchange) response(msg message, requestID, method string, result any) error {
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

func (x *exchange) prompt(ctx context.Context, turn Turn) (Result, error) {
	x.watch = newWatch(turn.CheckApprovals)
	requestID, err := x.send("session/prompt", map[string]any{
		"sessionId": x.session,
		"prompt":    []map[string]string{{"type": "text", "text": turn.Prompt}},
	})
	if err != nil {
		return Result{}, err
	}
	if x.handler.Session != nil {
		x.handler.Session(x.session)
	}
	asks, cancel := context.WithCancel(ctx)
	defer cancel()
	x.asks, x.events, x.stop = asks, make(chan event), make(chan struct{})
	defer close(x.stop)
	go x.read()
	var result Result
	for {
		ev := <-x.events
		switch {
		case ev.answer != nil:
			err = x.answered(*ev.answer)
		case ev.err != nil:
			err = ev.err
		default:
			var done bool
			if done, err = x.handle(ev, requestID, &result); done && err == nil {
				if result.StopReason == "" {
					err = errors.New("OpenCode returned no prompt stop reason")
				}
				return result, err
			}
		}
		if err != nil {
			return Result{}, err
		}
	}
}

func (x *exchange) read() {
	post := func(ev event) bool {
		select {
		case x.events <- ev:
			return true
		case <-x.stop:
			return false
		}
	}
	for x.in.Scan() {
		if !post(event{line: bytes.Clone(x.in.Bytes()), end: x.consumed}) {
			return
		}
	}
	err := io.ErrUnexpectedEOF
	if scanErr := x.in.Err(); scanErr != nil {
		err = fmt.Errorf("read OpenCode ACP message: %w", scanErr)
	}
	post(event{err: err})
}

func (x *exchange) handle(ev event, requestID string, result *Result) (bool, error) {
	var msg message
	if err := json.Unmarshal(ev.line, &msg); err != nil || msg.Version != "2.0" {
		return false, errors.New("invalid OpenCode ACP message")
	}
	switch {
	case msg.Method == "":
		return true, x.response(msg, requestID, "session/prompt", result)
	case len(msg.ID) == 0:
		return false, x.notify(msg, ev.end)
	}
	return false, x.request(msg)
}

func (x *exchange) notify(msg message, end int64) error {
	if msg.Method != "session/update" {
		return nil
	}
	up, ok := x.sessionUpdate(msg.Params)
	if !ok {
		return nil
	}
	if up.Kind == "tool_call" || up.Kind == "tool_call_update" {
		if err := x.watch.update(up.ToolCall, end); err != nil {
			return err
		}
	}
	if x.handler.Update != nil {
		x.handler.Update(up)
	}
	return nil
}

func (x *exchange) sessionUpdate(raw json.RawMessage) (Update, bool) {
	var params struct {
		Session string `json:"sessionId"`
		Update  Update `json:"update"`
	}
	if json.Unmarshal(raw, &params) != nil || params.Session != x.session {
		return Update{}, false
	}
	return params.Update, true
}

type permit struct {
	tool          ToolCall
	allow, reject string
}

func (x *exchange) request(msg message) error {
	if x.ended() {
		if p, ours, _ := x.parse(msg.Params); ours && msg.Method == "session/request_permission" {
			return x.watch.deny(p.tool)
		}
		return nil
	}
	key, ok := idKey(msg.ID)
	if !ok {
		return errors.New("invalid OpenCode ACP message")
	}
	if x.watch.holds(key) {
		return x.watch.fail(errIDReused)
	}
	if msg.Method != "session/request_permission" {
		return x.refuse(msg)
	}
	p, ours, valid := x.parse(msg.Params)
	if !ours {
		return x.refuse(msg)
	}
	if !valid || p.allow == "" {
		if err := x.watch.deny(p.tool); err != nil {
			return err
		}
		if !valid {
			p.reject = ""
		}
		return x.reply(msg.ID, p.reject)
	}
	seq, asked, err := x.watch.ask(p.tool, key)
	if err != nil {
		return err
	}
	if !asked {
		return x.reply(msg.ID, p.reject)
	}
	var ask func(context.Context) bool
	if x.handler.Ask != nil {
		ask = x.handler.Ask(p.tool)
	}
	go func() {
		a := answer{seq: seq, id: msg.ID, allow: p.allow, reject: p.reject, allowed: ask != nil && ask(x.asks)}
		select {
		case x.events <- event{answer: &a}:
		case <-x.stop:
		}
	}()
	return nil
}

func (x *exchange) parse(raw json.RawMessage) (p permit, ours, valid bool) {
	var request struct {
		Session string   `json:"sessionId"`
		Tool    ToolCall `json:"toolCall"`
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	decoded := json.Unmarshal(raw, &request)
	if request.Session != x.session || request.Tool.ID == "" {
		return p, false, false
	}
	p.tool = request.Tool
	if decoded != nil {
		return p, true, false
	}
	seen := make(map[string]bool, len(request.Options))
	for _, option := range request.Options {
		if option.ID == "" || seen[option.ID] {
			return p, true, false
		}
		seen[option.ID] = true
		switch option.Kind {
		case "allow_once":
			if p.allow != "" {
				return p, true, false
			}
			p.allow = option.ID
		case "reject_once":
			if p.reject != "" {
				return p, true, false
			}
			p.reject = option.ID
		}
	}
	return p, true, true
}

func (x *exchange) ended() bool { return x.asks.Err() != nil }

func (x *exchange) answered(a answer) error {
	if x.ended() {
		return nil
	}
	choice := a.reject
	if a.allowed {
		choice = a.allow
	}
	if !x.watch.current(a.seq) {
		choice, a.allowed = "", false
	}
	if err := x.reply(a.id, choice); err != nil {
		return err
	}
	x.watch.answered(a.seq, a.allowed, x.received.Load())
	return nil
}

func (x *exchange) reply(id json.RawMessage, option string) error {
	outcome := map[string]string{"outcome": "cancelled"}
	if option != "" {
		outcome = map[string]string{"outcome": "selected", "optionId": option}
	}
	return x.respond(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"outcome": outcome}})
}

func (x *exchange) refuse(msg message) error {
	if msg.Method == "session/request_permission" {
		return x.reply(msg.ID, "")
	}
	return x.respond(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
}

func (x *exchange) respond(v map[string]any) error {
	if err := x.out.Encode(v); err != nil {
		return fmt.Errorf("write OpenCode ACP reply: %w", err)
	}
	return nil
}
