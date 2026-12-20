package opencodeacp

import (
	"bytes"
	"context"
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

type refusePrompt struct{}

func (refusePrompt) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"method":"session/prompt"`)) {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestSessionIsNotReportedUntilThePromptIsWritten(t *testing.T) {
	for _, session := range []string{"", "ses_test"} {
		in := strings.NewReader(initialized + "\n" + created + "\n")
		var reported string
		_, err := Run(t.Context(), in, refusePrompt{}, Turn{Session: session, Prompt: "profile guidance"}, Handler{
			Session: func(id string) { reported = id },
		})
		if !errors.Is(err, io.ErrClosedPipe) || reported != "" {
			t.Fatalf("session %q: reported %q after a failed prompt write: %v", session, reported, err)
		}
	}
}

func TestRunStreamsAndUsesOncePermissions(t *testing.T) {
	w := &scriptedWriter{msgs: make(chan message, 64)}
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	var session string
	var updates []Update
	done := make(chan outcome, 1)
	go func() {
		r, err := Run(t.Context(), pr, w, Turn{
			Directory: "/work", Model: "opencode-go/test", Prompt: "test prompt", CheckApprovals: true,
			MCP: []MCPServer{{Type: "http", Name: "taskto", URL: "http://localhost:8081/cli-mcp", Headers: []Header{{Name: "Authorization", Value: "Bearer synthetic"}}}},
		}, Handler{
			Session: func(s string) { session = s },
			Update:  func(u Update) { updates = append(updates, u) },
			Ask:     yes,
		})
		done <- outcome{r, err}
	}()
	p := &peer{t: t, stdout: pw, w: w, done: done}
	read := func(method string, id int) message {
		t.Helper()
		m := p.next()
		if m.Method != method || string(m.ID) != strconv.Itoa(id) {
			t.Fatalf("request = %+v, want %s %d", m, method, id)
		}
		return m
	}
	read("initialize", 1)
	p.feed(initialized)
	if m := read("session/new", 2); !strings.Contains(string(m.Params), "Bearer synthetic") {
		t.Fatal("missing TaskTo MCP header")
	}
	p.feed(created)
	read("session/set_config_option", 3)
	p.feed(perm(`"before-prompt"`, "tool-0", "execute"))
	wantReply(t, p.next(), `"before-prompt"`, "")
	p.feed(`{"jsonrpc":"2.0","id":3,"result":{}}`)
	read("session/prompt", 4)
	p.feed(
		update("tool-1", "pending", "execute"),
		perm(`"approval"`, "tool-1", "execute"),
	)
	p.expect(`"approval"`, "tool-1-allow")
	p.feed(
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_other","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"wrong session"}}}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}}}`,
		update("tool-1", "completed", ""),
		`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn","usage":{"inputTokens":12,"outputTokens":3}}}`,
	)
	o := p.finish()
	if o.err != nil || o.result.StopReason != "end_turn" || o.result.Usage == nil || o.result.Usage.Input != 12 || o.result.Usage.Output != 3 {
		t.Fatalf("prompt result = %+v, %v", o.result, o.err)
	}
	if session != "ses_test" || len(updates) != 3 || updates[1].Kind != "agent_message_chunk" || updates[2].ID != "tool-1" {
		t.Fatalf("session = %q, updates = %+v", session, updates)
	}
}

func TestNothingBeforeThePromptIsReplayedOrRemembered(t *testing.T) {
	var handed int
	asked := 0
	w := &scriptedWriter{msgs: make(chan message, 64)}
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	done := make(chan outcome, 1)
	go func() {
		r, err := Run(t.Context(), pr, w, Turn{CheckApprovals: true, Model: "m"}, Handler{
			Update: func(Update) { handed++ },
			Ask:    func(ToolCall) func(context.Context) bool { asked++; return func(context.Context) bool { return true } },
		})
		done <- outcome{r, err}
	}()
	p := &peer{t: t, stdout: pw, w: w, done: done}
	p.next()
	p.feed(initialized)
	p.next()
	p.feed(created)
	if m := p.next(); m.Method != "session/set_config_option" {
		t.Fatalf("message = %+v", m)
	}
	p.feed(update("early", "completed", "execute"), perm("0", "early", "execute"))
	wantReply(t, p.next(), "0", "")
	p.feed(`{"jsonrpc":"2.0","id":3,"result":{}}`)
	if m := p.next(); m.Method != "session/prompt" {
		t.Fatalf("message = %+v", m)
	}
	p.feed(`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn"}}`)
	if o := p.finish(); o.err != nil || handed != 0 || asked != 0 {
		t.Fatalf("error = %v, updates handed on %d, owner asked %d times", o.err, handed, asked)
	}
}

func TestRunResumesAndReportsAuthRequired(t *testing.T) {
	var out bytes.Buffer
	authError := `{"jsonrpc":"2.0","id":3,"error":{"code":-32000,"message":"synthetic sensitive upstream detail"}}`
	_, err := Run(t.Context(), strings.NewReader(strings.Join([]string{initialized, created, authError}, "\n")), &out,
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
		if _, err := Run(t.Context(), strings.NewReader(tc.wire), io.Discard, Turn{}, Handler{}); err == nil || !strings.Contains(err.Error(), tc.want) {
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
			if _, err := Run(t.Context(), in, &out, Turn{Session: tc.session, MCP: servers}, Handler{}); err != nil {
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
