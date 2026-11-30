package cliworker

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChangedOf(t *testing.T) {
	card := map[string]any{"id": 9, "board_id": 4, "title": "Call the bank"}
	docAnswer := map[string]any{"commit": "c", "doc": map[string]any{"path": "notes/a.md"}}
	cases := []struct {
		name   string
		tool   string
		input  any
		answer any
		ok     bool
		want   *Changed
	}{
		{
			name: "mcp__taskto__write_doc", tool: "mcp__taskto__write_doc", ok: true,
			input:  map[string]any{"space_id": 3, "path": "notes/a.md", "content": "secret-body"},
			answer: docAnswer,
			want:   &Changed{Kind: "doc", Change: "created", Space: 3, Path: "notes/a.md"},
		},
		{
			name: "taskto__create_card", tool: "taskto__create_card", ok: true,
			input:  map[string]any{"space_id": 3, "board_id": 4, "title": "Call the bank"},
			answer: card,
			want:   &Changed{Kind: "card", Change: "created", Space: 3, Board: 4, Card: 9, Title: "Call the bank"},
		},
		{
			name: "taskto.run_app_action", tool: "taskto.run_app_action", ok: true,
			input:  map[string]any{"space_id": 3, "app_id": 5, "action": "add"},
			answer: map[string]any{"kind": "insert", "id": 12, "changed": true},
			want:   &Changed{Kind: "record", Change: "created", Space: 3, App: 5, Record: 12},
		},
		{
			name: "use_tool", tool: "use_tool", ok: true,
			input: map[string]any{
				"tool_name":  "taskto__update_card",
				"tool_input": map[string]any{"space_id": 3, "board_id": 4, "card_id": 9, "version": 1},
			},
			answer: card,
			want:   &Changed{Kind: "card", Change: "edited", Space: 3, Board: 4, Card: 9, Title: "Call the bank"},
		},
		{
			name: "move_doc", tool: "mcp__taskto__move_doc", ok: true,
			input:  map[string]any{"space_id": 3, "from": "a.md", "to": "b/a.md"},
			answer: map[string]any{"commit": "c", "doc": map[string]any{"path": "b/a.md"}},
			want:   &Changed{Kind: "doc", Change: "moved", Space: 3, Path: "b/a.md", From: "a.md"},
		},
		{
			name: "delete_doc", tool: "mcp__taskto__delete_doc", ok: true,
			input:  map[string]any{"space_id": 3, "path": "a.md"},
			answer: map[string]any{"commit": "c"},
			want:   &Changed{Kind: "doc", Change: "deleted", Space: 3, Path: "a.md"},
		},
		{
			name: "restore_doc", tool: "mcp__taskto__restore_doc", ok: true,
			input:  map[string]any{"space_id": 3, "path": "a.md"},
			answer: docAnswer,
			want:   &Changed{Kind: "doc", Change: "restored", Space: 3, Path: "notes/a.md"},
		},
		{
			name: "write_doc edited", tool: "mcp__taskto__write_doc", ok: true,
			input:  map[string]any{"space_id": 3, "path": "notes/a.md", "base_version": "v1"},
			answer: docAnswer,
			want:   &Changed{Kind: "doc", Change: "edited", Space: 3, Path: "notes/a.md"},
		},
		{
			name: "move_card", tool: "taskto__move_card", ok: true,
			input:  map[string]any{"space_id": 3, "board_id": 4, "card_id": 9},
			answer: card,
			want:   &Changed{Kind: "card", Change: "moved", Space: 3, Board: 4, Card: 9, Title: "Call the bank"},
		},
		{
			name: "archive_card", tool: "taskto.archive_card", ok: true,
			input:  map[string]any{"space_id": 3, "board_id": 4, "card_id": 9},
			answer: card,
			want:   &Changed{Kind: "card", Change: "archived", Space: 3, Board: 4, Card: 9, Title: "Call the bank"},
		},
		{
			name: "restore_card", tool: "mcp__taskto__restore_card", ok: true,
			input:  map[string]any{"space_id": 3, "board_id": 4, "card_id": 9},
			answer: card,
			want:   &Changed{Kind: "card", Change: "restored", Space: 3, Board: 4, Card: 9, Title: "Call the bank"},
		},
		{
			name: "set_blocked", tool: "mcp__taskto__set_blocked", ok: true,
			input:  map[string]any{"space_id": 3, "board_id": 4, "card_id": 9},
			answer: card,
			want:   &Changed{Kind: "card", Change: "edited", Space: 3, Board: 4, Card: 9, Title: "Call the bank"},
		},
		{
			name: "comment_card", tool: "mcp__taskto__comment_card", ok: true,
			input:  map[string]any{"space_id": 3, "board_id": 4, "card_id": 9, "body": "secret-note"},
			answer: map[string]any{"id": 70, "card_id": 9},
			want:   &Changed{Kind: "card", Change: "commented", Space: 3, Board: 4, Card: 9},
		},
		{
			name: "create_board", tool: "mcp__taskto__create_board", ok: true,
			input:  map[string]any{"space_id": 3, "name": "Plans"},
			answer: map[string]any{"id": 4, "space_id": 3, "name": "Plans"},
			want:   &Changed{Kind: "board", Change: "created", Space: 3, Board: 4, Title: "Plans"},
		},
		{
			name: "update_board", tool: "mcp__taskto__update_board", ok: true,
			input:  map[string]any{"space_id": 8, "board_id": 4},
			answer: map[string]any{"id": 4, "space_id": 3, "name": "Plans"},
			want:   &Changed{Kind: "board", Change: "edited", Space: 3, Board: 4, Title: "Plans"},
		},
		{
			name: "create_app", tool: "mcp__taskto__create_app", ok: true,
			input:  map[string]any{"space_id": 3, "name": "Expenses", "definition": map[string]any{"secret": "no"}},
			answer: map[string]any{"id": 5, "space_id": 3, "name": "Expenses"},
			want:   &Changed{Kind: "app", Change: "created", Space: 3, App: 5, Title: "Expenses"},
		},
		{
			name: "update_app", tool: "mcp__taskto__update_app", ok: true,
			input:  map[string]any{"space_id": 3, "app_id": 5},
			answer: map[string]any{"id": 5, "space_id": 3, "name": "Expenses"},
			want:   &Changed{Kind: "app", Change: "edited", Space: 3, App: 5, Title: "Expenses"},
		},
		{
			name: "install_app_template", tool: "mcp__taskto__install_app_template", ok: true,
			input:  map[string]any{"space_id": 3, "template_id": "invoicing"},
			answer: map[string]any{"id": 6, "space_id": 3, "name": "Invoicing"},
			want:   &Changed{Kind: "app", Change: "created", Space: 3, App: 6, Title: "Invoicing"},
		},
		{
			name: "duplicate_app", tool: "mcp__taskto__duplicate_app", ok: true,
			input:  map[string]any{"space_id": 3, "app_id": 5, "destination_space_id": 8},
			answer: map[string]any{"id": 7, "space_id": 8, "name": "Expenses copy"},
			want:   &Changed{Kind: "app", Change: "created", Space: 8, App: 7, Title: "Expenses copy"},
		},
		{
			name: "record update", tool: "taskto.run_app_action", ok: true,
			input:  map[string]any{"space_id": 3, "app_id": 5, "action": "pay", "id": 12},
			answer: map[string]any{"kind": "update", "id": 12, "changed": true},
			want:   &Changed{Kind: "record", Change: "edited", Space: 3, App: 5, Record: 12},
		},
		{
			name: "record delete", tool: "taskto__run_app_action", ok: true,
			input:  map[string]any{"space_id": 3, "app_id": 5, "action": "remove"},
			answer: map[string]any{"kind": "delete", "id": 12, "changed": true},
			want:   &Changed{Kind: "record", Change: "deleted", Space: 3, App: 5, Record: 12},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := changedOf(c.tool, mustJSON(t, c.input), mustJSON(t, c.answer), c.ok)
			if got == nil || *got != *c.want {
				t.Fatalf("changed = %+v, want %+v", got, c.want)
			}
			if strings.Contains(mustJSON(t, got), "secret") {
				t.Fatalf("change holds the tool body: %s", mustJSON(t, got))
			}
		})
	}

	write := mustJSON(t, map[string]any{"space_id": 3, "path": "notes/a.md", "content": "secret-body"})
	written := mustJSON(t, docAnswer)
	for _, c := range []struct {
		name, tool, input, answer string
		ok                        bool
	}{
		{"failed", "mcp__taskto__write_doc", write, written, false},
		{"other server", "mcp__other__write_doc", write, written, true},
		{"not a taskto tool", "edit", write, written, true},
		{"shell", "Bash", write, written, true},
		{"malformed input", "mcp__taskto__write_doc", "{", written, true},
		{"malformed answer", "mcp__taskto__write_doc", write, "{", true},
		{"answer not an object", "mcp__taskto__write_doc", write, "[]", true},
		{"reader", "mcp__taskto__read_doc", write, written, true},
		{"unchanged record", "taskto.run_app_action", mustJSON(t, map[string]any{"space_id": 3, "app_id": 5}), mustJSON(t, map[string]any{"kind": "insert", "id": 12, "changed": false}), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := changedOf(c.tool, c.input, c.answer, c.ok); got != nil {
				t.Fatalf("changed = %+v, want nil", got)
			}
		})
	}

	long := strings.Repeat("你", 250)
	got := changedOf("mcp__taskto__create_card", mustJSON(t, map[string]any{"space_id": 3, "board_id": 4}), mustJSON(t, map[string]any{"id": 9, "board_id": 4, "title": long}), true)
	if got == nil || utf8.RuneCountInString(got.Title) != maxChangeTitle || got.Title != strings.Repeat("你", maxChangeTitle) {
		t.Fatalf("title = %q (%d runes)", gotTitle(got), runeCount(got))
	}
	over := strings.Repeat("a", maxChangePath+1)
	if got := changedOf("mcp__taskto__write_doc", mustJSON(t, map[string]any{"space_id": 3, "path": over}), mustJSON(t, map[string]any{"commit": "c"}), true); got != nil {
		t.Fatalf("overlong path listed: %+v", got)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gotTitle(c *Changed) string {
	if c == nil {
		return ""
	}
	return c.Title
}

func runeCount(c *Changed) int {
	if c == nil {
		return -1
	}
	return utf8.RuneCountInString(c.Title)
}
