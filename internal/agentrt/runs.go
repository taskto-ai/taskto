package agentrt

import (
	"context"
	"net/http"
)

type Runs struct {
	Runs     []SettledRun `json:"runs"`
	Messages []RunMessage `json:"messages"`
	Pending  bool         `json:"pending"`
}

type SettledRun struct {
	ID         int64  `json:"id"`
	StartedAt  int64  `json:"startedAt,omitempty"`
	EndedAt    int64  `json:"endedAt,omitempty"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	End        int64  `json:"end,omitempty"`
	HandedOver int64  `json:"handedOver,omitempty"`
}

type RunMessage struct {
	ID        int64  `json:"id"`
	Run       int64  `json:"run,omitempty"`
	Author    int64  `json:"author,omitempty"`
	RequestID string `json:"requestId,omitempty"`
	ByServer  bool   `json:"byServer,omitempty"`
	Continued bool   `json:"continued,omitempty"`
	Automatic bool   `json:"automatic,omitempty"`
}

func (c *Client) Runs(ctx context.Context, conversation, after, since int64) (Runs, error) {
	var out Runs
	err := c.do(ctx, http.MethodGet, "/conversations/"+itoa(conversation)+"/runs?after="+itoa(after)+"&since="+itoa(since), nil, &out)
	return out, err
}
