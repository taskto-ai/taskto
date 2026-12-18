package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/auth"
)

func listedTools(t *testing.T, s *mcp.Server) []*mcp.Tool {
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
	var tools []*mcp.Tool
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 100 {
			t.Fatal("the tool list has no end")
		}
		listed, err := client.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		tools = append(tools, listed.Tools...)
		if listed.NextCursor == "" {
			return tools
		}
		cursor = listed.NextCursor
	}
}

func advertisedClass(tool *mcp.Tool) agenttools.Class {
	class, _ := tool.Meta[ClassMetaKey].(string)
	return agenttools.Class(class)
}

func TestEveryToolAnyServerOffersHasAClass(t *testing.T) {
	grant := &auth.AssistantGrant{Open: "ask", Change: true, Files: true, Routines: true, Shared: true}
	assistant := &agenttools.Assistant{AssistantClient: auth.AssistantClient{Token: auth.Token{Assistant: grant, ReadConversations: true}}}
	reads := toolServer("test", instructions, nil, false, true, false, 0, contextCaller)
	addConversationReads(reads, nil, agenttools.SurfaceAgent)
	type offer struct {
		surface agenttools.Surface
		server  *mcp.Server
	}
	for name, o := range map[string]offer{
		"assistant":    {agenttools.SurfaceAssistant, assistantServer("test", nil, assistant)},
		"conversation": {agenttools.SurfaceAgent, reads},
		"tokens":       {agenttools.SurfaceAgent, toolServer("test", instructions, nil, false, true, false, 0, contextCaller)},
		"turns":        {agenttools.SurfaceAgent, toolServer("test", turnInstructions, nil, true, false, false, 0, contextCaller)},
		"computers":    {agenttools.SurfaceAgent, toolServer("test", nodeInstructions, nil, false, true, true, nodePageSize, contextCaller)},
	} {
		tools := listedTools(t, o.server)
		if len(tools) == 0 {
			t.Fatalf("%s offers no tools", name)
		}
		for _, tool := range tools {
			advertised := advertisedClass(tool)
			switch {
			case !advertised.Valid():
				t.Errorf("%s offers %s with no valid class (%q)", name, tool.Name, advertised)
			default:
				if want, ok := agenttools.ClassOf(o.surface, tool.Name); !ok || want != advertised {
					t.Errorf("%s offers %s as %s, the lookup says %q", name, tool.Name, advertised, want)
				}
			}
		}
	}
}

func TestTheComputersServerListsMoreThanOnePage(t *testing.T) {
	s := toolServer("test", nodeInstructions, nil, false, true, true, nodePageSize, contextCaller)
	if got := len(listedTools(t, s)); got <= nodePageSize {
		t.Fatalf("the computers' server lists %d tools, no more than one page of %d: the class test would see only the first", got, nodePageSize)
	}
}

func TestAnAssistantsRegistrationsAreClassedApartFromTheAgents(t *testing.T) {
	grant := &auth.AssistantGrant{Open: "ask", Change: true, Files: true, Routines: true, Shared: true}
	assistant := &agenttools.Assistant{AssistantClient: auth.AssistantClient{Token: auth.Token{Assistant: grant, ReadConversations: true}}}
	got := map[string]agenttools.Class{}
	for _, tool := range listedTools(t, assistantServer("test", nil, assistant)) {
		got[tool.Name] = advertisedClass(tool)
	}
	if got["wait_conversations"] != agenttools.ClassExternal {
		t.Errorf("the assistant's wait_conversations starts dependent conversations but is %s", got["wait_conversations"])
	}
	if agent, _ := agenttools.ClassOf(agenttools.SurfaceAgent, "wait_conversations"); agent != agenttools.ClassRead {
		t.Errorf("the sidecar's wait_conversations only polls but is %s", agent)
	}
}

func TestNoToolIsRegisteredWithoutAClass(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if file == "mcpserver.go" {
			want = 1
		}
		if got := strings.Count(string(src), ".AddTool("); got != want {
			t.Errorf("%s calls AddTool %d times, want %d: register tools through addClassed", file, got, want)
		}
	}
}
