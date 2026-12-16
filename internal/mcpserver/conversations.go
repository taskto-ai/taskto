package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/auth"
)

type conversationGrant struct {
	accounts *auth.Service
	user     int64
	token    auth.Token
}

func (g conversationGrant) Recheck(ctx context.Context) error {
	allowed, err := g.accounts.CanReadConversations(ctx, g.user, g.token)
	if err != nil {
		return err
	}
	if !allowed {
		return &agenttools.Refusal{Status: http.StatusForbidden, Message: "conversation access has changed"}
	}
	return nil
}

func addConversationReads(s *mcp.Server, tools *agenttools.Service) {
	conversationTools(s, tools, false)
}

func conversationTools(s *mcp.Server, tools *agenttools.Service, shared bool) {
	closed := false
	add := func(name, description string, schema json.RawMessage) {
		s.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: schema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closed}}, handler(tools, contextCaller))
	}
	if !shared {
		for _, d := range agenttools.Definitions() {
			if d.Name == "search_conversations" && d.ReadOnly && !d.NoMCP && !d.ConversationOnly {
				add(d.Name, "Search titles and the newest 256 KiB of message text in conversations you own in this workspace, including archived conversations. Results include matching passages and conversation IDs. If incomplete is true, recent changes may still be indexing.", d.InputSchema)
			}
		}
	}
	list, read, whose := "list_conversations", "read_conversation", "your own"
	if shared {
		list, read, whose = "list_shared_conversations", "read_shared_conversation", "other people’s shared"
	}
	add(list, "List "+whose+" unarchived conversations in this workspace, newest first. The default limit is 10.",
		json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":20}},"additionalProperties":false}`))
	add(read, "Read "+whose+" conversation in this workspace by conversation_id. Returns user and assistant text only. Pass next_offset as offset to continue.",
		json.RawMessage(`{"type":"object","properties":{"conversation_id":{"type":"integer","minimum":1},"offset":{"type":"integer","minimum":0}},"required":["conversation_id"],"additionalProperties":false}`))
}

func assistantServer(version string, tools *agenttools.Service, a *agenttools.Assistant) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "taskto", Title: "taskto.ai", Version: version},
		&mcp.ServerOptions{Instructions: "Use only the tools granted to this assistant in this workspace."})
	closed := false
	for _, d := range agenttools.Definitions() {
		if d.Offered(false, true) && a.Allows(d.Name) {
			s.AddTool(&mcp.Tool{Name: d.Name, Description: d.Description, InputSchema: d.InputSchema, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: d.ReadOnly, OpenWorldHint: &closed}}, handler(tools, contextCaller))
		}
	}
	if a.Token.ReadConversations {
		addConversationReads(s, tools)
	}
	if a.Token.Assistant.Shared {
		conversationTools(s, tools, true)
	}
	addAssistantActions(s, tools, a)
	return s
}

func addAssistantActions(s *mcp.Server, tools *agenttools.Service, a *agenttools.Assistant) {
	add := func(name, description, fields, required string, read bool) {
		if !a.Allows(name) {
			return
		}
		schema := json.RawMessage(`{"type":"object","properties":{` + fields + `},"required":[` + required + `],"additionalProperties":false}`)
		s.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: schema, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: read}}, handler(tools, contextCaller))
	}
	const id = `"conversation_id":{"type":"integer","minimum":1}`
	const prompt = `"prompt":{"type":"string","minLength":1,"maxLength":16384}`
	add("open_conversation", "Start a text conversation or ask the owner in their inbox. For a pending result poll conversation_request. Specify both provider and model or neither.", prompt+`,"title":{"type":"string","maxLength":200},"provider":{"type":"string"},"model":{"type":"string"},"effort":{"enum":["low","medium","high","default"]}`, `"prompt"`, false)
	for _, name := range []string{"activate_routine", "run_routine", "delete_routine"} {
		add(name, "Request this action from the routine owner in the inbox. Requires confirmation even in automatic mode. Poll conversation_request.", `"routine_id":{"type":"integer","minimum":1}`, `"routine_id"`, false)
	}
	add("conversation_request", "Check an inbox request from this assistant.", `"request_id":{"type":"integer","minimum":1}`, `"request_id"`, true)
	add("send_message", "Send text to a private conversation this assistant opened.", id+","+prompt, `"conversation_id","prompt"`, false)
	add("stop_conversation", "Stop work in a private conversation this assistant opened.", id, `"conversation_id"`, false)
	add("wait_conversation", "Wait up to 20 seconds for this assistant's latest message. Read the conversation separately.", id+`,"seconds":{"type":"integer","minimum":1,"maximum":20}`, `"conversation_id"`, true)
}
