//go:build unix

package cliaccounts

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/providers"
)

func (e *turnEnv) viaOf(c *client, cli cliworker.CLI) providers.Via {
	e.t.Helper()
	labelled := stateOf(e.t, e.agree(c, cli), cli)
	runnable, err := e.svc.RunnableChoices(context.Background(), e.askingAs(c), cliChoices(cli), nil)
	if err != nil || len(runnable) != 1 {
		e.t.Fatalf("runnable = %+v, %v", runnable, err)
	}
	if labelled.Via != runnable[0].Via {
		e.t.Fatalf("the model list says %q and the new chat %q", labelled.Via, runnable[0].Via)
	}
	return labelled.Via
}

func TestOnlyAnOpenCodeWithNoKeyIsTheFreeModels(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	if got := o.viaOf(o.other, cliworker.OpenCode); got != providers.ViaFreeModels {
		t.Fatalf("with no account OpenCode is %q, want the free models", got)
	}
	conv := o.conversation(o.other)
	if d := done(o.turn(conv, turnBody{Turn: "t1", CLI: "opencode", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if got := o.viaOf(o.other, cliworker.OpenCode); got != providers.ViaFreeModels {
		t.Fatalf("after the first turn OpenCode is %q, want the free models still", got)
	}
	if got := o.viaOf(o.owner, cliworker.OpenCode); got != "" {
		t.Fatalf("with the person's own key OpenCode is %q, want a connected agent", got)
	}
}

func TestASharedAccountIsTheWorkspacesAndALoginIsThePersons(t *testing.T) {
	e := newTurnEnv(t)
	e.setMode(e.other, "own")
	e.connectedOwn(e.other, "connected")
	if got := e.viaOf(e.other, cliworker.Claude); got != "" {
		t.Fatalf("a person's login is %q", got)
	}
	e.owner.addShared(e.ws, cliworker.Claude, "")
	e.setMode(e.other, "shared")
	if got := e.viaOf(e.other, cliworker.Claude); got != providers.ViaSharedAccount {
		t.Fatalf("a shared account is %q", got)
	}
}

func TestAnAgentThatCantAskIsMarkedSoItIsNoOrdinaryDefault(t *testing.T) {
	if got := (choice{row: row{ref: ref{cli: cliworker.Antigravity}}}).via(); got != providers.ViaConsent {
		t.Fatalf("Antigravity is %q", got)
	}
}
