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
	return s
}
