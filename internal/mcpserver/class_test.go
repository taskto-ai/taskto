package mcpserver

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/auth"
)

func listedNames(t *testing.T, s *mcp.Server) []string {
	t.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	ctx := t.Context()
	session, err := s.Connect(ctx, serverSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	listed, err := client.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestEveryToolAnyServerOffersHasAClass(t *testing.T) {
	grant := &auth.AssistantGrant{Open: "ask", Change: true, Files: true, Routines: true, Shared: true}
	assistant := &agenttools.Assistant{AssistantClient: auth.AssistantClient{Token: auth.Token{Assistant: grant, ReadConversations: true}}}
	reads := toolServer("test", instructions, nil, false, true, false, 0, contextCaller)
	addConversationReads(reads, nil)
	for name, server := range map[string]*mcp.Server{
		"assistant":    assistantServer("test", nil, assistant),
		"conversation": reads,
		"tokens":       toolServer("test", instructions, nil, false, true, false, 0, contextCaller),
		"turns":        toolServer("test", turnInstructions, nil, true, false, false, 0, contextCaller),
		"computers":    toolServer("test", nodeInstructions, nil, false, true, true, nodePageSize, contextCaller),
	} {
		names := listedNames(t, server)
		if len(names) == 0 {
			t.Fatalf("%s offers no tools", name)
		}
		for _, tool := range names {
			if class, ok := agenttools.ClassOf(tool); !ok {
				t.Errorf("%s offers %s, which has no class", name, tool)
			} else if !class.Valid() {
				t.Errorf("%s offers %s with the unknown class %q", name, tool, class)
			}
		}
	}
}
