package cliworker

import "testing"

func TestHookActionKind(t *testing.T) {
	cases := map[string]ActionKind{
		"Bash": ActionCommand, "exec_command": ActionCommand, "local_shell": ActionCommand,
		"Edit": ActionEdit, "Write": ActionEdit, "apply_patch": ActionEdit,
		"Read": ActionRead, "Grep": ActionRead,
		"WebFetch": ActionWeb, "WebSearch": ActionWeb,
		"mcp__x__y": ActionOther, "": ActionOther,
	}
	for tool, want := range cases {
		if got := hookActionKind(tool); got != want {
			t.Errorf("hookActionKind(%q) = %q, want %q", tool, got, want)
		}
	}
}

func TestACPActionKind(t *testing.T) {
	cases := map[string]ActionKind{
		"execute": ActionCommand, "edit": ActionEdit, "delete": ActionEdit, "move": ActionEdit,
		"read": ActionRead, "search": ActionRead, "fetch": ActionWeb,
		"think": ActionOther, "other": ActionOther, "": ActionOther,
	}
	for kind, want := range cases {
		if got := acpActionKind(kind); got != want {
			t.Errorf("acpActionKind(%q) = %q, want %q", kind, got, want)
		}
	}
}
