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

type Surface string

const (
	SurfaceAgent     Surface = "agent"
	SurfaceAssistant Surface = "assistant"
)

var conversationReadClasses = map[string]Class{
	"list_conversations": ClassRead,
	"read_conversation":  ClassRead,
}

var assistantToolClasses = map[string]Class{
	"list_shared_conversations": ClassRead,
	"read_shared_conversation":  ClassRead,
	"list_waiting_prompts":      ClassRead,
	"read_server_load":          ClassRead,
	"wait_conversation":         ClassRead,
	"read_question":             ClassRead,
	"list_cli_accounts":         ClassRead,
	"open_conversation":         ClassExternal,
	"open_conversations":        ClassExternal,
	"wait_conversations":        ClassExternal,
	"conversation_request":      ClassExternal,
	"send_message":              ClassExternal,
	"answer_question":           ClassExternal,
	"switch_cli_account":        ClassExternal,
	"activate_routine":          ClassExternal,
	"run_routine":               ClassExternal,
	"stop_conversation":         ClassWrite,
	"rename_conversation":       ClassWrite,
	"conclude_conversation":     ClassWrite,
	"delete_routine":            ClassDestructive,
}

var sidecarToolClasses = map[string]Class{
	"cli_turn": ClassExternal,
}

func ConversationReadClasses() map[string]Class { return cloneClasses(conversationReadClasses) }

func AssistantToolClasses() map[string]Class { return cloneClasses(assistantToolClasses) }

func SidecarToolClasses() map[string]Class { return cloneClasses(sidecarToolClasses) }

func cloneClasses(in map[string]Class) map[string]Class {
	out := make(map[string]Class, len(in))
	for name, class := range in {
		out[name] = class
	}
	return out
}

func ClassOf(surface Surface, name string) (Class, bool) {
	if strings.HasPrefix(name, ConnectorPrefix) {
		return ClassExternal, true
	}
	if surface == SurfaceAssistant {
		if class, ok := assistantToolClasses[name]; ok {
			return class, true
		}
	}
	for _, d := range Definitions() {
		if d.Name == name {
			return d.Class, d.Class.Valid()
		}
	}
	if class, ok := conversationReadClasses[name]; ok {
		return class, true
	}
	if surface == SurfaceAgent {
		class, ok := sidecarToolClasses[name]
		return class, ok
	}
	return "", false
}
