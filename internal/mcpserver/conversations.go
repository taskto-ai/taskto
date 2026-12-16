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
	closed := false
	add := func(name, description string, schema json.RawMessage) {
		s.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: schema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closed}}, handler(tools, contextCaller))
	}
	for _, d := range agenttools.Definitions() {
		if d.Name == "search_conversations" && d.ReadOnly && !d.NoMCP && !d.ConversationOnly {
			add(d.Name, "Search titles and the newest 256 KiB of message text in conversations you own in this workspace, including archived conversations. Results include matching passages and conversation IDs. If incomplete is true, recent changes may still be indexing.", d.InputSchema)
		}
	}
	add("list_conversations", "List your most recently updated, unarchived conversations in this workspace, newest first. The default limit is 10.",
		json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":20}},"additionalProperties":false}`))
	add("read_conversation", "Read your conversation in this workspace by conversation_id. Returns user and assistant text only. Pass next_offset as offset to continue.",
		json.RawMessage(`{"type":"object","properties":{"conversation_id":{"type":"integer","minimum":1},"offset":{"type":"integer","minimum":0}},"required":["conversation_id"],"additionalProperties":false}`))
}
