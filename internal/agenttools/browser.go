package agenttools

import (
	"context"
	"encoding/json"
	"net/http"

	"taskto.ai/taskto/internal/browser"
)

var browserTools = []string{
	"browser_tabs", "browser_open", "browser_navigate", "browser_snapshot", "browser_click",
	"browser_type", "browser_press", "browser_close", "browser_help",
}

var browserReads = map[string]bool{"browser_tabs": true, "browser_snapshot": true}

func (s *Service) browserTool(name string) tool {
	run := func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		if s.o.Browser == nil {
			return nil, &Refusal{Status: http.StatusConflict, Message: "the agent browser is off on this server"}
		}
		if c.Conversation == 0 {
			return nil, &Refusal{Status: http.StatusForbidden, Message: "the browser tools work only in a taskto.ai conversation"}
		}
		return s.o.Browser.Call(ctx, c.Workspace, c.User, c.Conversation, name, args)
	}
	if !browserReads[name] {
		return run
	}
	private := s.ownerOnly(run, true, browserRefusal)
	return func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		if usesPersonalBrowser(args) {
			return private(ctx, c, args)
		}
		return run(ctx, c, args)
	}
}

func usesPersonalBrowser(args json.RawMessage) bool {
	var a struct {
		Browser browser.Kind `json:"browser"`
	}
	if json.Unmarshal(args, &a) != nil {
		return true
	}
	return a.Browser != browser.Testing
}
