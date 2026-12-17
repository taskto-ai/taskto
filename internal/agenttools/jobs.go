package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
)

type JobTools interface {
	Call(ctx context.Context, workspace, user, conversation int64, name string, args json.RawMessage, approval string) (any, error)
}

var jobTools = map[string]bool{"start_job": false, "list_jobs": true, "read_job": true, "stop_job": false, "wait_for_job": false}

func (s *Service) jobTool(name string, readOnly bool) tool {
	return func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		switch {
		case s.o.Jobs == nil:
			return nil, &Refusal{Status: http.StatusConflict, Message: "background jobs are off on this server"}
		case !c.OnComputer || c.Token != "" || c.Conversation <= 0:
			return nil, &Refusal{Status: http.StatusForbidden, Message: "background jobs run only on a person's own computer, from a conversation's turn there"}
		case !readOnly && c.Last == nil:
			return nil, &Refusal{Status: http.StatusForbidden, Message: "the owner has not allowed this call"}
		}
		return s.o.Jobs.Call(ctx, c.Workspace, c.User, c.Conversation, name, args, ApprovalOf(ctx))
	}
}
