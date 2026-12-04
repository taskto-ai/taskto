package cliworker

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

type nodeCall struct {
	name string
	run  func(c *Remote) error
	ok   string
	want int
}

func nodeCalls() []nodeCall {
	ctx, acct := context.Background(), nodeAccount()
	start := NodeTurnSpec{ID: "t1", User: acct.User, Identity: acct.Identity, CLI: Claude, Conversation: 7, Prompt: "p", TTLMillis: 1000, Session: "00000000-0000-4000-8000-000000000001"}
	guard := func() *NodeEventGuard { return NewNodeEventGuard(Claude, start.Session, "", nil) }
	return []nodeCall{
		{"health", func(c *Remote) error { _, err := c.NodeHealth(ctx); return err }, validHealth(), 200},
		{"start", func(c *Remote) error { _, err := c.StartNodeTurn(ctx, start); return err }, `{"attached":false}`, 200},
		{"turns", func(c *Remote) error { _, err := c.NodeTurns(ctx, acct); return err }, `{"turns":[]}`, 200},
		{"turn", func(c *Remote) error { _, err := c.NodeTurn(ctx, acct, "t1"); return err }, `{"id":"t1","user":7,"conversation":7,"cli":"claude","over":false}`, 200},
		{"events", func(c *Remote) error { _, _, err := c.NodeEvents(ctx, acct, "t1", 0, guard()); return err }, `{"events":[],"done":false}`, 200},
		{"stop", func(c *Remote) error { _, err := c.StopNodeTurn(ctx, acct, "t1"); return err }, `{"over":true}`, 200},
		{"permissions", func(c *Remote) error { _, err := c.NodePermissions(ctx, acct, 7); return err }, `{"requests":[]}`, 200},
		{"answer", func(c *Remote) error { return c.NodeAnswer(ctx, acct, 7, "q", true) }, "", 204},
		{"swap", func(c *Remote) error {
			return c.SwapToolsToken(ctx, acct, "t1", NodeToolsToken{Token: "node-local-token-0123456789", Seq: 1})
		}, "", 204},
	}
}

func TestEachNodeMethodAcceptsOnlyItsOwnStatus(t *testing.T) {
	for _, call := range nodeCalls() {
		for _, status := range []int{200, 201, 202, 204} {
			t.Run(call.name+"/"+http.StatusText(status), func(t *testing.T) {
				c := nodeClient(t, http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
					if status == 204 {
						rw.WriteHeader(204)
						return
					}
					writeJSON(rw, status, call.ok)
				}))
				err := call.run(c)
				if status == call.want && errors.Is(err, ErrBadReply) {
					t.Fatalf("its own status %d was refused: %v", status, err)
				}
				if status != call.want && !errors.Is(err, ErrBadReply) {
					t.Fatalf("status %d was accepted: %v", status, err)
				}
			})
		}
	}
}

func TestEveryNodeMethodRefusesAContainerRemote(t *testing.T) {
	c := NewRemote("/nonexistent.sock")
	for _, call := range nodeCalls() {
		if err := call.run(c); !errors.Is(err, ErrNotStrictRemote) {
			t.Errorf("%s: err = %v", call.name, err)
		}
	}
}
