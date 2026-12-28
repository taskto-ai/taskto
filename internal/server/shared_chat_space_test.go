package server

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/conversations"
)

type oneSnapshot struct {
	conversations.Runtime
	event func() string
}

type snapshotWatch struct {
	ctx  context.Context
	left []string
}

func (r oneSnapshot) Watch(ctx context.Context, _ int64) (conversations.Watch, error) {
	return &snapshotWatch{ctx: ctx, left: []string{r.event()}}, nil
}

func (w *snapshotWatch) Next() (agentrt.Event, error) {
	if len(w.left) == 0 {
		<-w.ctx.Done()
		return agentrt.Event{}, io.EOF
	}
	raw := json.RawMessage(w.left[0])
	w.left = nil
	return agentrt.Event{Type: "value", Raw: raw}, nil
}

func (*snapshotWatch) Close() error { return nil }

func TestRemovingSomeoneFromASpaceTakesItsStepsOutOfTheirOpenChatAtOnce(t *testing.T) {
	const plan = "the team's plan"
	var team int64
	runtime := oneSnapshot{event: func() string {
		return fmt.Sprintf(`{"type":"value","value":{"entries":[{"id":1,"kind":"pi.assistant","model":[{"role":"assistant","timestamp":4102444800000,"content":[{"type":"toolCall","id":"c1","name":"read_doc","arguments":{"space_id":%d,"path":%q}}]}]}],"docs":{}}}`, team, plan)
	}}
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Conversations = conversations.New(sqlDB, func(context.Context) (conversations.Runtime, error) { return runtime, nil })
	})
	team = s.team
	chat := s.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, usage_mark) VALUES (?, ?, 500, 'Plans', 0) RETURNING id`, s.one, s.alice.id)
	s.exec("INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')", chat, s.bob.id)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/workspaces/%d/conversations/%d/events", strings.TrimSuffix(s.mcpURL, "/mcp"), s.one, chat), nil)
	if err != nil {
		t.Fatal(err)
	}
	sameOrigin(s.bob.cookie)(req)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	lines := bufio.NewScanner(res.Body)
	next := func() string {
		t.Helper()
		for lines.Scan() {
			if said, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				return said
			}
		}
		t.Fatalf("the stream (%d) ended: %v", res.StatusCode, lines.Err())
		return ""
	}
	if got := next(); !strings.Contains(got, plan) {
		t.Fatalf("a member of the space gets %s, want the step", got)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", s.one, s.team, s.bob.id), nil); code != http.StatusNoContent && code != http.StatusOK {
		t.Fatalf("remove = %d %v", code, body)
	}
	if got := next(); strings.Contains(got, plan) || !strings.Contains(got, "private_step") {
		t.Fatalf("once removed from the space the chat gets %s, want the step withheld", got)
	}
}
