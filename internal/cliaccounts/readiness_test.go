//go:build unix

package cliaccounts

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/providers"
)

func (e *turnEnv) readiness(c *client, clis ...cliworker.CLI) []providers.Choice {
	e.t.Helper()
	got, err := e.svc.Readiness(context.Background(), e.ws, c.id, cliChoices(clis...))
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

func readyIDs(models []providers.ModelChoice) []string {
	out := []string{}
	for _, m := range models {
		if m.State == providers.StateReady {
			out = append(out, m.ID)
		}
	}
	return out
}

func idsOf(models []providers.ModelChoice) []string {
	out := []string{}
	for _, m := range models {
		out = append(out, m.ID)
	}
	return out
}

func (e *turnEnv) agree(c *client, clis ...cliworker.CLI) []providers.Choice {
	e.t.Helper()
	labelled := e.readiness(c, clis...)
	p := e.askingAs(c)
	runnable, err := e.svc.RunnableChoices(context.Background(), p, cliChoices(clis...), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	byProvider := map[string][]string{}
	for _, r := range runnable {
		byProvider[r.Provider] = idsOf(r.Models)
	}
	for _, l := range labelled {
		if got, want := readyIDs(l.Models), byProvider[l.Provider]; !slices.Equal(got, append([]string{}, want...)) {
			e.t.Fatalf("%s: the model list calls %v ready, the runnable list offers %v", l.Provider, got, want)
		}
		if (l.State == providers.StateReady) != (len(byProvider[l.Provider]) > 0) {
			e.t.Fatalf("%s: state %q against %d runnable models", l.Provider, l.State, len(byProvider[l.Provider]))
		}
	}
	got := providers.DefaultOf(providers.RunnableOf(labelled))
	want := providers.DefaultOf(runnable)
	if (got == nil) != (want == nil) || got != nil && *got != *want {
		e.t.Fatalf("the model list's default is %+v, the interactive default is %+v", got, want)
	}
	return labelled
}

func stateOf(t *testing.T, choices []providers.Choice, cli cliworker.CLI) providers.Choice {
	t.Helper()
	for _, c := range choices {
		if c.Provider == providers.CLIProviderPrefix+string(cli) {
			return c
		}
	}
	t.Fatalf("no choice for %s in %+v", cli, choices)
	return providers.Choice{}
}

func TestACLIWithNoAccountNeedsSetupAndAConnectedOneIsReady(t *testing.T) {
	e := newTurnEnv(t)
	e.setMode(e.other, "own")
	c := stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude)
	if c.State != providers.StateNeedsSetup || c.Reason != providers.ReasonCLINotConnected {
		t.Fatalf("an own-account member with no account: %q %q", c.State, c.Reason)
	}
	for _, m := range c.Models {
		if m.State != providers.StateNeedsSetup || m.Reason != providers.ReasonCLINotConnected {
			t.Fatalf("model %s: %q %q", m.ID, m.State, m.Reason)
		}
	}

	e.connectedOwn(e.other, "reconnect")
	c = stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude)
	if c.State != providers.StateNeedsSetup || c.Reason != providers.ReasonCLIReconnect {
		t.Fatalf("an account that needs a new sign-in: %q %q", c.State, c.Reason)
	}

	e.connectedOwn(e.other, "connected")
	c = stateOf(t, e.agree(e.other, cliworker.Claude, cliworker.Codex), cliworker.Claude)
	if c.State != providers.StateReady || c.Reason != "" || len(readyIDs(c.Models)) != len(everyModel) {
		t.Fatalf("a connected account: %+v", c)
	}
}

func TestACLIWithoutAnAccountOfItsKindIsNotMadeReadyByAnotherCLIsAccount(t *testing.T) {
	e := newTurnEnv(t)
	e.setMode(e.other, "own")
	e.connectedOwn(e.other, "connected")
	got := e.agree(e.other, cliworker.Claude, cliworker.Codex)
	if c := stateOf(t, got, cliworker.Codex); c.State != providers.StateNeedsSetup || c.Reason != providers.ReasonCLINotConnected {
		t.Fatalf("Codex with only a Claude account: %q %q", c.State, c.Reason)
	}
}

func TestSharedOnlyModeNeedsASharedAccountOfThatCLI(t *testing.T) {
	e := newTurnEnv(t)
	e.setMode(e.other, "shared")
	e.connectedOwn(e.other, "connected")
	if c := stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude); c.State != providers.StateNeedsSetup || c.Reason != providers.ReasonCLISharedNone {
		t.Fatalf("shared-only with no shared account: %q %q", c.State, c.Reason)
	}
	e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	got := e.agree(e.other, cliworker.Claude, cliworker.Codex)
	if c := stateOf(t, got, cliworker.Claude); c.State != providers.StateNeedsSetup {
		t.Fatalf("a shared Codex account made Claude %q", c.State)
	}
	if c := stateOf(t, got, cliworker.Codex); c.State != providers.StateReady {
		t.Fatalf("a shared Codex account: Codex is %q %q", c.State, c.Reason)
	}
}

func TestASharedAccountPinnedToAModelMakesOnlyThatModelReady(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	e.setMode(e.other, "shared")
	if _, err := e.db.Exec(`UPDATE cli_shared_accounts SET model = 'sonnet'`); err != nil {
		t.Fatal(err)
	}
	c := stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude)
	if c.State != providers.StateReady || !slices.Equal(readyIDs(c.Models), []string{"sonnet"}) {
		t.Fatalf("pinned to sonnet: %+v", c)
	}
	for _, m := range c.Models {
		if m.ID != "sonnet" && (m.State != providers.StateUnavailable || m.Reason != providers.ReasonCLIModelPinned) {
			t.Fatalf("model %s of a shared account pinned to sonnet: %q %q", m.ID, m.State, m.Reason)
		}
	}
	if _, err := e.db.Exec(`UPDATE cli_shared_accounts SET model = 'haiku'`); err != nil {
		t.Fatal(err)
	}
	c = stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude)
	if c.State != providers.StateUnavailable || c.Reason != providers.ReasonCLIModelPinned {
		t.Fatalf("pinned to a model the list lacks: %q %q", c.State, c.Reason)
	}
}

func TestEachMembersReadinessIsTheirOwn(t *testing.T) {
	e := newTurnEnv(t)
	e.setMode(e.other, "own")
	e.setMode(e.owner, "own")
	e.connectedOwn(e.other, "connected")
	if c := stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude); c.State != providers.StateReady {
		t.Fatalf("the member with the account: %q", c.State)
	}
	if _, err := e.db.Exec(`DELETE FROM cli_accounts WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	if c := stateOf(t, e.agree(e.owner, cliworker.Claude), cliworker.Claude); c.State != providers.StateNeedsSetup {
		t.Fatalf("another member's account made the owner's Claude %q", c.State)
	}
}

func TestFreeOpenCodeIsReadyBeforeSignInAndWritesNoAccountRow(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	before := o.accountRows()
	c := stateOf(t, o.agree(o.other, cliworker.OpenCode), cliworker.OpenCode)
	if c.State != providers.StateReady || len(readyIDs(c.Models)) != len(everyModel) {
		t.Fatalf("OpenCode's free models for a member with no account: %+v", c)
	}
	if after := o.accountRows(); after != before {
		t.Fatalf("reading readiness wrote account rows: %d before, %d after", before, after)
	}
	o.setMode(o.other, "shared")
	if c := stateOf(t, o.agree(o.other, cliworker.OpenCode), cliworker.OpenCode); c.State != providers.StateNeedsSetup {
		t.Fatalf("OpenCode in shared-only mode: %q %q", c.State, c.Reason)
	}
	expect(t, o.other.importKey("opencode", keyGood), http.StatusOK)
	o.setMode(o.other, "own")
	if c := stateOf(t, o.agree(o.other, cliworker.OpenCode), cliworker.OpenCode); c.State != providers.StateReady {
		t.Fatalf("OpenCode with a saved account: %q", c.State)
	}
}

func TestACLIThatIsNotInstalledIsUnavailableAndOneWithWorkersOffIsToo(t *testing.T) {
	e := newTurnEnv(t)
	e.setMode(e.other, "own")
	e.connectedOwn(e.other, "connected")
	counted := e.countedRemote()
	counted.offer(map[cliworker.CLI]bool{cliworker.Claude: true}, false)
	got := e.agree(e.other, cliworker.Claude, cliworker.Codex)
	if c := stateOf(t, got, cliworker.Claude); c.State != providers.StateReady {
		t.Fatalf("an installed CLI: %q %q", c.State, c.Reason)
	}
	if c := stateOf(t, got, cliworker.Codex); c.State != providers.StateUnavailable || c.Reason != providers.ReasonCLINotInstalled {
		t.Fatalf("a CLI the worker doesn't have: %q %q", c.State, c.Reason)
	}
	counted.offer(nil, true)
	for _, c := range e.agree(e.other, cliworker.Claude) {
		if c.State != providers.StateUnavailable || c.Reason != providers.ReasonCLINotInstalled {
			t.Fatalf("a worker that can't be asked offers %s as %q %q", c.Provider, c.State, c.Reason)
		}
	}

	off := newEnv(t, Off, nil)
	for _, c := range func() []providers.Choice {
		got, err := off.svc.Readiness(context.Background(), 1, 1, cliChoices(cliworker.Claude))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}() {
		if c.State != providers.StateUnavailable || c.Reason != providers.ReasonCLIOff {
			t.Fatalf("workers off: %q %q", c.State, c.Reason)
		}
	}
}

func TestReadingReadinessWritesNothingAndAsksTheWorkerOncePerRequest(t *testing.T) {
	e := newTurnEnv(t)
	counted := e.countedRemote()
	e.setMode(e.other, "own")
	e.connectedOwn(e.other, "connected")
	before := e.accountRows()
	e.readiness(e.other, fourCLIs...)
	if n := counted.requests(); n != 1 {
		t.Fatalf("the worker was asked %d times for four CLIs, want once", n)
	}
	if after := e.accountRows(); after != before {
		t.Fatalf("reading readiness changed cli_accounts: %d before, %d after", before, after)
	}
}

func TestACLIOnAPairedComputerIsReadyOnlyWhereATurnWouldRunAndNeverFromAnotherPersonsComputer(t *testing.T) {
	e := newTurnEnvWith(t, func(c *cliworker.Config) { delete(c.Bins, cliworker.Claude) })
	n := e.realNode(e.owner.id, clitest.Scenario{})
	if c := stateOf(t, e.agree(e.owner, cliworker.Claude), cliworker.Claude); c.State == providers.StateReady {
		t.Fatalf("no account anywhere, yet %q", c.State)
	}
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	if c := stateOf(t, e.agree(e.owner, cliworker.Claude), cliworker.Claude); c.State != providers.StateReady {
		t.Fatalf("an account on the person's online computer: %q %q", c.State, c.Reason)
	}
	if c := stateOf(t, e.agree(e.other, cliworker.Claude), cliworker.Claude); c.State == providers.StateReady {
		t.Fatalf("another person's computer made the CLI ready: %q", c.State)
	}
	e.link().drop(n.id)
	if c := stateOf(t, e.agree(e.owner, cliworker.Claude), cliworker.Claude); c.State == providers.StateReady {
		t.Fatalf("a computer that is offline: %q", c.State)
	} else if c.Reason != providers.ReasonCLIComputerDown {
		t.Fatalf("a computer that is offline: reason %q", c.Reason)
	}
	e.svc.SetNodes(nil)
	if c := stateOf(t, e.agree(e.owner, cliworker.Claude), cliworker.Claude); c.State != providers.StateUnavailable {
		t.Fatalf("no node directory: %q %q", c.State, c.Reason)
	}
}
