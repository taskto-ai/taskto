package opencodeacp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
)

const initialized = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}`
const created = `{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_test"}}`
const prompted = `{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`
const permission = `{"jsonrpc":"2.0","id":"approval","method":"session/request_permission","params":{"sessionId":"ses_test","toolCall":{"toolCallId":"tool-1","title":"Run a tool","rawInput":{"command":"pwd"}},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"always","kind":"allow_always"},{"optionId":"deny","kind":"reject_once"}]}}`

func TestRunStreamsAndUsesOncePermissions(t *testing.T) {
	var out bytes.Buffer
	var session string
	var updates []Update
	var permissions []ToolCall
	input := []string{
		initialized,
		created,
		strings.Replace(permission, `"approval"`, `"before-prompt"`, 1),
		`{"jsonrpc":"2.0","id":3,"result":{}}`,
		permission,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_other","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"wrong session"}}}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_test","update":{"sessionUpdate":"tool_call_update","toolCallId":"tool-1","status":"completed","content":[]}}}`,
		`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn","usage":{"inputTokens":12,"outputTokens":3}}}`,
	}
	result, err := Run(strings.NewReader(strings.Join(input, "\n")), &out, Turn{
		Directory: "/work", Model: "opencode-go/test", Prompt: "test prompt",
		MCP: []MCPServer{{Type: "http", Name: "taskto", URL: "http://localhost:8081/cli-mcp", Headers: []Header{{Name: "Authorization", Value: "Bearer synthetic"}}}},
	}, Handler{
		Session: func(s string) { session = s },
		Update:  func(u Update) { updates = append(updates, u) },
		Allow:   func(tool ToolCall) bool { permissions = append(permissions, tool); return true },
	})
	if err != nil || result.StopReason != "end_turn" || result.Usage == nil || result.Usage.Input != 12 || result.Usage.Output != 3 {
		t.Fatalf("prompt result = %+v, %v", result, err)
	}
	if session != "ses_test" || len(permissions) != 1 || permissions[0].ID != "tool-1" {
		t.Fatalf("session = %q, permissions = %+v", session, permissions)
	}
	if len(updates) != 2 || updates[0].Kind != "agent_message_chunk" || updates[1].ID != "tool-1" {
		t.Fatalf("updates = %+v", updates)
	}
	d := json.NewDecoder(&out)
	for i, method := range []string{"initialize", "session/new", "session/set_config_option", "session/prompt"} {
		var msg message
		if err := d.Decode(&msg); err != nil || msg.Method != method || string(msg.ID) != strconv.Itoa(i+1) {
			t.Fatalf("request %d = %+v, %v", i+1, msg, err)
		}
		if method == "session/new" {
			if !strings.Contains(string(msg.Params), "Bearer synthetic") {
				t.Fatal("missing TaskTo MCP header")
			}
		}
		if method == "session/set_config_option" {
			var reply message
			if err := d.Decode(&reply); err != nil || string(reply.ID) != `"before-prompt"` || string(reply.Result) != `{"outcome":{"outcome":"cancelled"}}` {
				t.Fatalf("pre-prompt permission reply = %s, %v", reply.Result, err)
			}
		}
	}
	var reply message
	if err := d.Decode(&reply); err != nil || string(reply.ID) != `"approval"` || string(reply.Result) != `{"outcome":{"optionId":"once","outcome":"selected"}}` {
		t.Fatalf("permission reply = %s, %v", reply.Result, err)
	}
}

func TestRunRefusesUnboundOrPersistentPermissions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request string
		want    string
		calls   int
	}{
		{"denied", permission, `"optionId":"deny"`, 1},
		{"wrong session", strings.ReplaceAll(permission, "ses_test", "ses_other"), `"outcome":"cancelled"`, 0},
		{"persistent only", strings.Replace(permission, `{"optionId":"once","kind":"allow_once"},`, "", 1), `"optionId":"deny"`, 0},
		{"duplicate option", strings.Replace(permission, `"optionId":"always"`, `"optionId":"once"`, 1), `"outcome":"cancelled"`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			calls := 0
			_, err := Run(strings.NewReader(strings.Join([]string{initialized, created, tc.request, prompted}, "\n")), &out, Turn{}, Handler{
				Allow: func(ToolCall) bool { calls++; return false },
			})
			if err != nil || calls != tc.calls || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("reply = %s, calls = %d, error = %v", &out, calls, err)
			}
		})
	}
}

func TestRunResumesAndReportsAuthRequired(t *testing.T) {
	var out bytes.Buffer
	authError := `{"jsonrpc":"2.0","id":3,"error":{"code":-32000,"message":"synthetic sensitive upstream detail"}}`
	_, err := Run(strings.NewReader(strings.Join([]string{initialized, created, authError}, "\n")), &out,
		Turn{Directory: "/work", Session: "ses_test"}, Handler{})
	if !errors.Is(err, ErrAuthRequired) || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("authentication error = %v", err)
	}
	if !strings.Contains(out.String(), `"method":"session/resume"`) || strings.Contains(out.String(), `"method":"session/new"`) {
		t.Fatalf("requests = %s", &out)
	}
}

func TestRunRefusesWrongVersionAndSession(t *testing.T) {
	for _, tc := range []struct {
		wire string
		want string
	}{
		{strings.Replace(initialized, "Version\":1", "Version\":2", 1), "unsupported ACP version"},
		{initialized + "\n" + strings.Replace(created, "ses_test", "../bad", 1), "invalid session ID"},
		{strings.Replace(initialized, `"id":1`, `"id":2`, 1), "unexpected OpenCode ACP response ID"},
	} {
		if _, err := Run(strings.NewReader(tc.wire), io.Discard, Turn{}, Handler{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("error = %v, want %q", err, tc.want)
		}
	}
}

func TestRunEncodesMCPHeadersAndUnsupportedRequestReply(t *testing.T) {
	const unknown = `{"jsonrpc":"2.0","id":"unknown","method":"unsupported/request","params":{}}`
	for _, tc := range []struct {
		method  string
		session string
	}{
		{"session/new", ""},
		{"session/resume", "ses_test"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			var out bytes.Buffer
			servers := []MCPServer{
				{Type: "http", Name: "public", URL: "https://public.example.test"},
				{Type: "http", Name: "taskto", URL: "https://tools.example.test", Headers: []Header{{Name: "Authorization", Value: "Bearer synthetic"}}},
			}
			in := strings.NewReader(strings.Join([]string{initialized, created, unknown, prompted}, "\n"))
			if _, err := Run(in, &out, Turn{Session: tc.session, MCP: servers}, Handler{}); err != nil {
				t.Fatal(err)
			}
			if servers[0].Headers != nil {
				t.Fatal("Run changed caller-owned MCP configuration")
			}
			d := json.NewDecoder(&out)
			for d.More() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params struct {
						MCP []MCPServer `json:"mcpServers"`
					} `json:"params"`
					Error struct {
						Code    int    `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				if err := d.Decode(&msg); err != nil {
					t.Fatal(err)
				}
				if msg.Method == tc.method {
					sent := msg.Params.MCP
					if len(sent) != 2 || sent[0].Headers == nil || len(sent[0].Headers) != 0 || len(sent[1].Headers) != 1 || sent[1].Headers[0] != servers[1].Headers[0] {
						t.Fatalf("MCP servers = %+v", sent)
					}
				}
				if string(msg.ID) == `"unknown"` {
					if msg.Error.Code != -32601 || msg.Error.Message != "Method not found" {
						t.Fatalf("unsupported request reply = %+v", msg.Error)
					}
					return
				}
			}
			t.Fatal("missing unsupported request reply")
		})
	}
}
