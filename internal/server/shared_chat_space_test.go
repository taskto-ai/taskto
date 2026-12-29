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
	"taskto.ai/taskto/internal/auth"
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

const teamPlan = "the team's plan"

type openChat struct {
	t       *testing.T
	runtime oneSnapshot
	space   int64
	status  int
	lines   *bufio.Scanner
}

func newOpenChat(t *testing.T) *openChat {
	c := &openChat{t: t}
	c.runtime = oneSnapshot{event: func() string {
		return fmt.Sprintf(`{"type":"value","value":{"entries":[{"id":1,"kind":"pi.assistant","model":[{"role":"assistant","timestamp":4102444800000,"content":[{"type":"toolCall","id":"c1","name":"read_doc","arguments":{"space_id":%d,"path":%q}}]}]}],"docs":{}}}`, c.space, teamPlan)
	}}
	return c
}

func (c *openChat) options(o *Options, sqlDB *sql.DB) {
	o.Conversations = conversations.New(sqlDB, func(context.Context) (conversations.Runtime, error) { return c.runtime, nil })
}

func (c *openChat) open(s *stack, space int64) {
	c.t.Helper()
	c.space = space
	chat := s.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, usage_mark) VALUES (?, ?, 500, 'Plans', 0) RETURNING id`, s.one, s.alice.id)
	s.exec("INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')", chat, s.bob.id)
	ctx, cancel := context.WithTimeout(c.t.Context(), 10*time.Second)
	c.t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/workspaces/%d/conversations/%d/events", strings.TrimSuffix(s.mcpURL, "/mcp"), s.one, chat), nil)
	if err != nil {
		c.t.Fatal(err)
	}
	sameOrigin(s.bob.cookie)(req)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { _ = res.Body.Close() })
	c.status, c.lines = res.StatusCode, bufio.NewScanner(res.Body)
	if got := c.next(); !strings.Contains(got, teamPlan) {
		c.t.Fatalf("a member of the space gets %s, want the step", got)
	}
}

func (c *openChat) next() string {
	c.t.Helper()
	for c.lines.Scan() {
		if said, ok := strings.CutPrefix(c.lines.Text(), "data: "); ok {
			return said
		}
	}
	c.t.Fatalf("the stream (%d) ended: %v", c.status, c.lines.Err())
	return ""
}

func (c *openChat) losesTheStep() {
	c.t.Helper()
	if got := c.next(); strings.Contains(got, teamPlan) || !strings.Contains(got, "private_step") {
		c.t.Fatalf("once removed from the space the chat gets %s, want the step withheld", got)
	}
}

func TestRemovingSomeoneFromASpaceTakesItsStepsOutOfTheirOpenChatAtOnce(t *testing.T) {
	chat := newOpenChat(t)
	s := newStackDB(t, chat.options)
	chat.open(s, s.team)
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", s.one, s.team, s.bob.id), nil); code != http.StatusNoContent && code != http.StatusOK {
		t.Fatalf("remove = %d %v", code, body)
	}
	chat.losesTheStep()
}

func TestADirectoryThatTakesASpaceAwayTakesItsStepsOutOfAnOpenChatAtOnce(t *testing.T) {
	chat := newOpenChat(t)
	s := newSCIMStackWith(t, []auth.SSOProvider{{ID: "idp", Name: "IdP", Issuer: scimIdP, ClientID: "client", ClientSecret: "secret"}}, chat.options)
	g := &groupStack{scimStack: s, token: s.issue(s.alice.cookie, s.one)}
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Engineering", g.bob.id)
	g.mapSpace(group, g.secret, "viewer")
	chat.open(s.stack, g.secret)
	if res := g.patchMembers(group, "remove", "members", g.bob.id); res.code >= 300 {
		t.Fatalf("remove from the group = %d %s", res.code, res.body)
	}
	chat.losesTheStep()
}
