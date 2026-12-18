package agenttools

import "strings"

type Class string

const (
	ClassRead        Class = "read"
	ClassWrite       Class = "write"
	ClassDestructive Class = "destructive"
	ClassExternal    Class = "external"
	ClassBrowser     Class = "browser"
	ClassComputer    Class = "computer"
)

const ConnectorPrefix = "team_"

func Classes() []Class {
	return []Class{ClassRead, ClassWrite, ClassDestructive, ClassExternal, ClassBrowser, ClassComputer}
}

func (c Class) Valid() bool {
	for _, known := range Classes() {
		if c == known {
			return true
		}
	}
	return false
}

var mcpToolClasses = map[string]Class{
	"list_conversations":        ClassRead,
	"read_conversation":         ClassRead,
	"list_shared_conversations": ClassRead,
	"read_shared_conversation":  ClassRead,
	"conversation_request":      ClassRead,
	"wait_conversation":         ClassRead,
	"open_conversations":        ClassWrite,
	"send_message":              ClassWrite,
	"activate_routine":          ClassWrite,
	"run_routine":               ClassWrite,
	"delete_routine":            ClassDestructive,
}

var sidecarToolClasses = map[string]Class{
	"cli_turn": ClassExternal,
}

func MCPToolClasses() map[string]Class { return cloneClasses(mcpToolClasses) }

func SidecarToolClasses() map[string]Class { return cloneClasses(sidecarToolClasses) }

func cloneClasses(in map[string]Class) map[string]Class {
	out := make(map[string]Class, len(in))
	for name, class := range in {
		out[name] = class
	}
	return out
}

func ClassOf(name string) (Class, bool) {
	if strings.HasPrefix(name, ConnectorPrefix) {
		return ClassExternal, true
	}
	for _, d := range Definitions() {
		if d.Name == name {
			return d.Class, d.Class.Valid()
		}
	}
	if class, ok := mcpToolClasses[name]; ok {
		return class, true
	}
	class, ok := sidecarToolClasses[name]
	return class, ok
}
