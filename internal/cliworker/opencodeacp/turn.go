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
	"strings"
	"sync"
)

const protocolVersion = 1
const maxMessage = 4 << 20

var ErrAuthRequired = errors.New("OpenCode needs you to sign in")
var ErrApprovalBypass = errors.New("OpenCode ran a tool that changes something without the owner's approval, so the turn was stopped")

var errTooManyTools = errors.New("OpenCode used more tool calls than the worker can check")
var errTooManyUpdates = errors.New("OpenCode sent too many messages while an answer was pending")
var errUntrackedRequest = errors.New("OpenCode asked for a permission the worker cannot track")

var mutatingKinds = []string{"execute", "edit", "delete", "move", "fetch"}

const (
	maxToolIDs         = 4096
	maxToolIDLen       = 256
	maxKindLen         = 32
	maxRequestsPerCall = 8
	maxRequestIDLen    = 64
	maxQueued          = 16 << 20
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
	Tripped func(error)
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

const queueEntryCost = 64

type budget struct {
	mu   sync.Mutex
	used int
}

func (b *budget) take(n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used+n > maxQueued {
		return false
	}
	b.used += n
	return true
}

func (b *budget) give(n int) {
	b.mu.Lock()
	b.used -= n
	b.mu.Unlock()
}

type feed struct {
	mu      sync.Mutex
	ready   *sync.Cond
	items   []incoming
	budget  *budget
	tripped error
	watch   *watch
	onTrip  func(error)
}

func newFeed(stdout io.Reader, w *watch, onTrip func(error)) *feed {
	f := &feed{watch: w, budget: w.budget, onTrip: onTrip}
	f.ready = sync.NewCond(&f.mu)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 16<<10), maxMessage)
	go func() {
		for scanner.Scan() {
			line := bytes.Clone(scanner.Bytes())
			if err := f.watch.observe(line); err != nil {
				f.trip(err)
				return
			}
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

func (f *feed) trip(err error) {
	f.mu.Lock()
	first := f.tripped == nil
	if first {
		f.tripped = err
	}
	f.ready.Broadcast()
	f.mu.Unlock()
	if first && f.onTrip != nil {
		f.onTrip(err)
	}
}

func (f *feed) failure() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tripped
}

func (f *feed) push(in incoming) bool {
	if !f.budget.take(len(in.line) + queueEntryCost) {
		f.trip(errTooManyUpdates)
		return false
	}
	f.mu.Lock()
	f.items = append(f.items, in)
	f.ready.Broadcast()
	f.mu.Unlock()
	return true
}

func (f *feed) pop() incoming {
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(f.items) == 0 && f.tripped == nil {
		f.ready.Wait()
	}
	if f.tripped != nil {
		return incoming{err: f.tripped}
	}
	in := f.items[0]
	f.items = f.items[1:]
	f.budget.give(len(in.line) + queueEntryCost)
	return in
}

type held struct {
	session string
	id      string
	kind    string
	status  string
}

func (h held) cost() int {
	return len(h.session) + len(h.id) + len(h.kind) + len(h.status) + queueEntryCost
}

type request struct {
	id      string
	kind    string
	allowed bool
}

type call struct {
	kind     string
	requests []request
}

type watch struct {
	mu       sync.Mutex
	enforce  bool
	session  string
	calls    map[string]*call
	held     []held
	heldCost int
	budget   *budget
}

func newWatch(enforce bool) *watch {
	return &watch{enforce: enforce, calls: map[string]*call{}, budget: &budget{}}
}

func shortKind(kind string) string {
	if len(kind) > maxKindLen {
		return strings.Clone(kind[:maxKindLen])
	}
	return kind
}

func (w *watch) bind(session string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.session = session
	pending := w.held
	w.held = nil
	w.budget.give(w.heldCost)
	w.heldCost = 0
	for _, h := range pending {
		if err := w.process(h); err != nil {
			return err
		}
	}
	return nil
}

func (w *watch) call(id string) (*call, error) {
	if len(id) > maxToolIDLen {
		return nil, errTooManyTools
	}
	c, known := w.calls[id]
	if !known {
		if len(w.calls) >= maxToolIDs {
			return nil, errTooManyTools
		}
		c = &call{}
		w.calls[id] = c
	}
	return c, nil
}

func (w *watch) observe(line []byte) error {
	if !w.enforce {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.observeLocked(line)
}

func parseMessage(line []byte) (message, bool) {
	var msg message
	if json.Unmarshal(line, &msg) != nil {
		return message{}, false
	}
	return msg, true
}

func decodeUpdate(msg message) (session string, call ToolCall, ok bool) {
	if msg.Method != "session/update" || len(msg.ID) != 0 {
		return "", ToolCall{}, false
	}
	var params struct {
		Session string `json:"sessionId"`
		Update  Update `json:"update"`
	}
	if json.Unmarshal(msg.Params, &params) != nil {
		return "", ToolCall{}, false
	}
	return params.Session, params.Update.ToolCall, true
}

type permissionRequest struct {
	Session string   `json:"sessionId"`
	Tool    ToolCall `json:"toolCall"`
	Options []struct {
		ID   string `json:"optionId"`
		Kind string `json:"kind"`
	} `json:"options"`
}

func decodeRequest(raw json.RawMessage) (permissionRequest, bool) {
	var request permissionRequest
	if json.Unmarshal(raw, &request) != nil || request.Session == "" || request.Tool.ID == "" {
		return permissionRequest{}, false
	}
	return request, true
}

func (w *watch) observeLocked(line []byte) error {
	msg, ok := parseMessage(line)
	if !ok {
		return nil
	}
	if msg.Method == "session/request_permission" && len(msg.ID) != 0 {
		asked, valid := decodeRequest(msg.Params)
		if !valid {
			return nil
		}
		return w.request(asked, string(msg.ID))
	}
	session, tool, isUpdate := decodeUpdate(msg)
	if !isUpdate || tool.ID == "" {
		return nil
	}
	h := held{session: session, id: tool.ID, kind: shortKind(tool.Kind)}
	if tool.Status == "completed" || tool.Status == "failed" {
		h.status = tool.Status
	}
	if w.session != "" {
		return w.process(h)
	}
	if !sessionID.MatchString(h.session) {
		return nil
	}
	if len(h.id) > maxToolIDLen {
		return errTooManyTools
	}
	if !w.budget.take(h.cost()) {
		return errTooManyUpdates
	}
	w.held = append(w.held, h)
	w.heldCost += h.cost()
	return nil
}

func (w *watch) request(asked permissionRequest, id string) error {
	if w.session == "" {
		return errUntrackedRequest
	}
	if asked.Session != w.session {
		return nil
	}
	c, err := w.call(asked.Tool.ID)
	if err != nil {
		return err
	}
	if len(id) > maxRequestIDLen || len(c.requests) >= maxRequestsPerCall || slices.ContainsFunc(c.requests, func(r request) bool { return r.id == id }) {
		return errUntrackedRequest
	}
	kind := shortKind(asked.Tool.Kind)
	if kind == "" {
		kind = c.kind
	}
	c.requests = append(c.requests, request{id: id, kind: kind})
	return nil
}

func (w *watch) process(h held) error {
	if h.session != w.session {
		return nil
	}
	c, err := w.call(h.id)
	if err != nil {
		return err
	}
	if h.kind != "" {
		c.kind = h.kind
	}
	if h.status == "" {
		return nil
	}
	requests := c.requests
	c.requests = nil
	if h.status == "failed" || approved(c.kind, requests) {
		return nil
	}
	return ErrApprovalBypass
}

func mutating(r request) bool { return slices.Contains(mutatingKinds, r.kind) }

func approved(kind string, requests []request) bool {
	required := kind
	if !slices.Contains(mutatingKinds, required) {
		i := slices.IndexFunc(requests, mutating)
		if i < 0 {
			return true
		}
		required = requests[i].kind
	}
	return !slices.ContainsFunc(requests, func(r request) bool { return !r.allowed }) &&
		slices.ContainsFunc(requests, func(r request) bool { return r.kind == required })
}

func (w *watch) answered(id, requestID string, granted bool) {
	if !w.enforce || id == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.calls[id]
	if c == nil {
		return
	}
	for i := range c.requests {
		if c.requests[i].id == requestID {
			c.requests[i].allowed = granted
			return
		}
	}
}

type exchange struct {
	in      *feed
	out     *json.Encoder
	handler Handler
	nextID  int
	session string
	watch   *watch
}

func Run(stdout io.Reader, stdin io.Writer, turn Turn, handler Handler) (Result, error) {
	w := newWatch(turn.Enforce)
	x := exchange{in: newFeed(stdout, w, handler.Tripped), out: json.NewEncoder(stdin), handler: handler, watch: w}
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
		if err := x.bind(); err != nil {
			return Result{}, err
		}
	} else {
		if !sessionID.MatchString(turn.Session) {
			return Result{}, errors.New("invalid OpenCode session ID")
		}
		params["sessionId"] = turn.Session
		if err := x.call("session/resume", params, nil); err != nil {
			return Result{}, err
		}
		x.session = turn.Session
		if err := x.bind(); err != nil {
			return Result{}, err
		}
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
		return x.failed(fmt.Errorf("write OpenCode ACP request: %w", err))
	}
	for {
		in := x.in.pop()
		if in.err != nil {
			if failure := x.in.failure(); failure != nil {
				return failure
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

func (x *exchange) bind() error {
	if err := x.watch.bind(x.session); err != nil {
		x.in.trip(err)
		return err
	}
	return nil
}

func (x *exchange) failed(err error) error {
	if failure := x.in.failure(); failure != nil {
		return failure
	}
	return err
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
	var tool ToolCall
	var granted bool
	asked := msg.Method == "session/request_permission"
	if asked {
		var outcome map[string]string
		outcome, tool, granted = x.permission(msg.Params, prompting)
		if failure := x.in.failure(); failure != nil {
			return failure
		}
		reply["result"] = map[string]any{"outcome": outcome}
	} else {
		reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
	}
	if err := x.out.Encode(reply); err != nil {
		return x.failed(fmt.Errorf("write OpenCode ACP reply: %w", err))
	}
	if asked {
		x.watch.answered(tool.ID, string(msg.ID), granted)
	}
	return nil
}

func (x *exchange) permission(raw json.RawMessage, prompting bool) (outcome map[string]string, tool ToolCall, granted bool) {
	outcome = map[string]string{"outcome": "cancelled"}
	request, ok := decodeRequest(raw)
	if !ok || request.Session != x.session {
		return outcome, ToolCall{}, false
	}
	tool = request.Tool
	if !prompting {
		return outcome, tool, false
	}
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
