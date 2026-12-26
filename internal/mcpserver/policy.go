package mcpserver

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agenttools"
)

const listProbe = "list_spaces"

func hideDenied(tools *agenttools.Service, resolve callerFunc) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if err != nil || method != "tools/list" || tools == nil {
				return result, err
			}
			listed, ok := result.(*mcp.ListToolsResult)
			if !ok {
				return result, err
			}
			kept := []*mcp.Tool{}
			if c, err := resolve(ctx, listProbe, nil); err == nil {
				if denied, err := tools.DeniedClasses(ctx, c.Workspace); err == nil {
					for _, tool := range listed.Tools {
						if !slices.Contains(denied, advertisedClass(tool)) && (!c.FileToolsOff || !agenttools.IsFileTool(tool.Name)) && offeredControl(c, tool.Name) {
							kept = append(kept, tool)
						}
					}
				}
			}
			listed.Tools = kept
			return listed, nil
		}
	}
}

func advertisedClass(tool *mcp.Tool) agenttools.Class {
	class, _ := tool.Meta[ClassMetaKey].(string)
	return agenttools.Class(class)
}

func offeredControl(c agenttools.Caller, name string) bool {
	return !agenttools.IsAppControlTool(name) || c.AppControl || c.Token == "" || c.Conversation != 0
}
