package cliworker

import (
	"encoding/json"
	"os"
	"strings"
)

type useToolCall struct {
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

func (t *Turn) heldReach() (reach, bool) {
	held, err := t.work.Stat()
	if err != nil {
		return reach{}, false
	}
	now, err := os.Stat(t.dir)
	if err != nil || !os.SameFile(held, now) {
		return reach{}, false
	}
	return reach{root: t.dir, base: t.dir, resolve: true}, true
}

func tasktoName(name string) bool { return toolNamePattern.MatchString(name) }

func tasktoCall(cli CLI, tool string, input json.RawMessage) bool {
	if cli != Grok {
		name, ok := strings.CutPrefix(tool, "mcp__"+toolsServer+"__")
		return ok && tasktoName(name)
	}
	if name, ok := strings.CutPrefix(tool, toolsServer+"__"); ok {
		return tasktoName(name)
	}
	if tool != "use_tool" {
		return false
	}
	var call useToolCall
	if decodeStrictBytes(input, &call) != nil || len(call.ToolInput) == 0 || call.ToolInput[0] != '{' {
		return false
	}
	name, ok := strings.CutPrefix(call.ToolName, toolsServer+"__")
	return ok && tasktoName(name)
}
