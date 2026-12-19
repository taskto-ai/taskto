//go:build unix

package cliaccounts

import (
	"context"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestAnAllowEverythingConversationAsksAgainAtItsNextTurnUnderANeverPolicy(t *testing.T) {
	e := newAgyTurnEnv(t)
	policy := agentpolicy.New(e.db)
	e.svc.SetAgentPolicy(policy)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.AllowAll {
		t.Fatalf("before the policy: %q, %v", got, err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "never")
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.Ask {
		t.Fatalf("under a never policy: %q, %v", got, err)
	}
	var stored string
	if err := e.db.QueryRow(`SELECT cli_permissions FROM conversations WHERE id = ?`, conv).Scan(&stored); err != nil || stored != "allow_all" {
		t.Fatalf("the owner's choice was rewritten instead of capped: %q, %v", stored, err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "owner_may")
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.AllowAll {
		t.Fatalf("after the policy was lifted: %q, %v", got, err)
	}
	e.svc.SetAgentPolicy(policytest.Failing{})
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.Ask {
		t.Fatalf("with an unreadable policy: %q, %v", got, err)
	}
}

func TestAntigravityIsRefusedWithItsOwnCodeUnderANeverPolicy(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	policy := agentpolicy.New(e.db)
	e.svc.SetAgentPolicy(policy)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "never")
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	var notice bool
	for _, ev := range events {
		notice = notice || (ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeAgentAntigravityDenied)
	}
	if d := done(events); d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "agent policy") || !notice {
		t.Fatalf("done = %+v, notice %v", d, notice)
	}
	if calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("the CLI ran under a never policy: %+v", calls)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "owner_may")
	events = e.turn(conv, turnBody{Turn: "t2", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK {
		t.Fatalf("after the policy was lifted: %+v", d)
	}
}

func TestADeniedExternalClassRefusesACodingAgentTurn(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	policy := agentpolicy.New(e.db)
	e.svc.SetAgentPolicy(policy)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, []string{"external"}, "owner_may")
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "external tools") {
		t.Fatalf("done = %+v", d)
	}
	if calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("the CLI ran with external denied: %+v", calls)
	}
}

func TestAComputersAdmissionCapsAllowEverythingByThePolicy(t *testing.T) {
	c := newComputerTools(t)
	policy := agentpolicy.New(c.db)
	c.svc.SetAgentPolicy(policy)
	c.allowAll()
	claims, ok := c.svc.readNodeToolsToken(c.token)
	if !ok {
		t.Fatal("the token is not readable")
	}
	admission := func() string {
		a, err := c.svc.admitNodeCall(context.Background(), c.db, claims, c.svc.clock().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		return a.permissions
	}
	if got := admission(); got != "allow_all" {
		t.Fatalf("before the policy: %q", got)
	}
	policytest.Put(t, policy, c.ws, c.owner.id, nil, "never")
	if got := admission(); got != "ask" {
		t.Fatalf("under a never policy: %q", got)
	}
}
