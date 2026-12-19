//go:build unix

package cliaccounts

import (
	"context"
	"testing"
)

func TestThePollRefusesWhereDispatchRefusesTheConversationsPrincipal(t *testing.T) {
	cases := map[string]struct {
		hold  func(c *computerTools)
		clear func(c *computerTools)
	}{
		"a participant": {
			hold:  func(c *computerTools) { c.addParticipant(c.conv) },
			clear: func(c *computerTools) { c.removeParticipants(c.conv) },
		},
		"a hold on the tools": {
			hold:  func(c *computerTools) { c.exec(`UPDATE conversations SET tools_held = 1 WHERE id = ?`, c.conv) },
			clear: func(c *computerTools) { c.exec(`UPDATE conversations SET tools_held = 0 WHERE id = ?`, c.conv) },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := newComputerTools(t)
			admit := c.admit(c.token, c.n.id)
			id := c.ask(admit, c.writeCall("shared.md"))
			poll := func() (string, error) {
				return c.svc.NodeApproval(context.Background(), c.n.id, c.token, id)
			}
			if state, err := poll(); err != nil || state != "pending" {
				t.Fatalf("before the conversation was shared: %q, %v", state, err)
			}
			tc.hold(c)
			claims, ok := c.svc.readNodeToolsToken(c.token)
			if !ok {
				t.Fatal("the token is not readable")
			}
			if _, err := c.svc.admitNodeCall(context.Background(), c.db, claims, c.svc.clock().UnixMilli()); err == nil {
				t.Fatalf("dispatch admitted a call with %s", name)
			}
			if state, err := poll(); err == nil {
				t.Fatalf("the poll answered %q with %s", state, name)
			}
			tc.clear(c)
			if state, err := poll(); err != nil || state != "pending" {
				t.Fatalf("after the conversation was unshared: %q, %v", state, err)
			}
		})
	}
}
