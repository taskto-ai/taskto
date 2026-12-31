package cliworker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker/opencodeacp"
)

func TestPendingTasktoInputsAndCommandsAreWholeButEventsStayShort(t *testing.T) {
	long := strings.Repeat("日", maxPermissionInput)
	input := `{"space_id":1,"content":"` + long + `","path":"plan.md","command":"not the input"}`
	for _, tc := range []struct{ tool, raw, want string }{
		{"mcp__taskto__write_doc", input, input},
		{"Bash", `{"command":"` + long + ` && echo end","description":"harmless"}`, long + " && echo end"},
	} {
		w := &Worker{cfg: Config{AskTimeout: 10 * time.Second}}
		turn := &Turn{spec: TurnSpec{CLI: Claude}, changed: make(chan struct{}), ended: make(chan struct{})}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.decide(turn, hookInput{Event: hookPermissionRequest, Tool: tc.tool, Input: json.RawMessage(tc.raw)})
		}()
		events, _, err := turn.Wait(ctx, 0)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		question := events[0].Permission
		turn.mu.Lock()
		p := turn.pending[question.ID]
		turn.mu.Unlock()
		p.answer <- false
		<-done
		if p.req.Tool != tc.tool || p.req.Input != tc.want || question.Input != cut(tc.want, maxPermissionInput) {
			t.Errorf("%s: pending %d bytes, event %d bytes", tc.tool, len(p.req.Input), len(question.Input))
		}
	}
}

func TestTasktoPermissionRequiresAnActualToolAndUnambiguousInput(t *testing.T) {
	const raw = `{"space_id":1,"path":"notes.md"}`
	const wrapped = `{"tool_name":"taskto__delete_doc","tool_input":` + raw + `}`
	for _, q := range []PermissionRequest{
		{Tool: "mcp__taskto__delete_doc", Input: raw, CLI: Claude},
		{Tool: "taskto__delete_doc", Input: raw, CLI: Grok},
		{Tool: "taskto.delete_doc", Input: raw, CLI: Codex},
		{Tool: "taskto_delete_doc", Input: raw, CLI: OpenCode},
		{Tool: "use_tool", Input: wrapped, CLI: Grok},
	} {
		if tool, args := q.TasktoInput(); tool != "delete_doc" || string(args) != raw {
			t.Errorf("%+v: %q %q", q, tool, args)
		}
	}
	fromComputer, err := CleanNodePermissions([]PermissionRequest{{ID: "q", Turn: "t1", Tool: "mcp__taskto__delete_doc", Input: raw}})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []PermissionRequest{
		fromComputer[0],
		{Tool: "mcp__other__delete_doc", Input: raw},
		{Tool: "Bash", Input: wrapped},
		{Tool: "mcp__taskto__delete_doc", Kind: ActionCommand, Input: raw},
		{Tool: "use_tool", CLI: Claude, Input: wrapped},
		{Tool: "use_tool", CLI: Grok, Input: strings.Replace(wrapped, "{", `{"tool_name":"other",`, 1)},
		{Tool: "mcp__taskto__delete_doc", Input: `{"path":"a.md","Path":"b.md"}`},
	} {
		if tool, _ := q.TasktoInput(); tool != "" {
			t.Errorf("%+v: got %q", q, tool)
		}
	}
}

func TestOpenCodePermissionKeepsTheActualNameAndInputAcrossUpdates(t *testing.T) {
	u := openCodeUpdates{calls: make(map[string]openCodeCall), emit: func(Event) {}}
	for _, tc := range []struct{ name, kind string }{{"taskto_write_doc", "other"}, {"shell", "execute"}} {
		want := strings.Repeat("x", maxToolText+100)
		raw := `{"command":"` + want + `"}`
		if tc.kind == "other" {
			want = raw
		}
		up := opencodeacp.ToolCall{ID: "a", Name: tc.name, Title: "taskto_create_card", ToolKind: tc.kind, RawInput: json.RawMessage(raw)}
		u.tool(up, nil)
		for _, req := range []opencodeacp.ToolCall{up, {ID: "a", ToolKind: tc.kind}} {
			if name, input := u.permissionDetails(req); name != tc.name || input != want {
				t.Errorf("got %q, input %d bytes", name, len(input))
			}
		}
	}
}
