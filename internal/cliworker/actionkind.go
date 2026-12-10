package cliworker

import "strings"

type ActionKind string

const (
	ActionCommand ActionKind = "command"
	ActionEdit    ActionKind = "edit"
	ActionRead    ActionKind = "read"
	ActionWeb     ActionKind = "web"
	ActionOther   ActionKind = "other"
)

func (k ActionKind) Valid() bool {
	switch k {
	case "", ActionCommand, ActionEdit, ActionRead, ActionWeb, ActionOther:
		return true
	}
	return false
}

func hookActionKind(tool string) ActionKind {
	name := strings.ToLower(tool)
	switch name {
	case "bash", "shell", "exec_command", "local_shell":
		return ActionCommand
	case "edit", "multiedit", "write", "notebookedit", "apply_patch":
		return ActionEdit
	case "read", "glob", "grep", "ls":
		return ActionRead
	case "webfetch", "websearch":
		return ActionWeb
	}
	return ActionOther
}

func acpActionKind(kind string) ActionKind {
	switch kind {
	case "execute":
		return ActionCommand
	case "edit", "delete", "move":
		return ActionEdit
	case "read", "search":
		return ActionRead
	case "fetch":
		return ActionWeb
	}
	return ActionOther
}
