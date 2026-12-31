package routines

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
)

func (w *runWorld) coding(own bool, accounts ...conversations.ChildAccount) {
	w.svc.SetLoginCheck(func(_ context.Context, _ *sql.Tx, _, user int64, provider, _, account string) (int64, bool, error) {
		for _, a := range accounts {
			if own && user == w.bob && "cli-"+a.CLI == provider && a.Account == account {
				return 7, true, nil
			}
		}
		return 0, false, nil
	})
	w.svc.SetCodingLogins(func(_ context.Context, _ *sql.Tx, _, user int64) (bool, []conversations.ChildAccount, error) {
		if user != w.bob {
			return own, nil, nil
		}
		return own, accounts, nil
	}, func(cli string) []string {
		if cli == "claude" {
			return []string{"default", "opus"}
		}
		return []string{"default"}
	})
}

func claudeAccount() conversations.ChildAccount {
	return conversations.ChildAccount{Account: "claude.1", CLI: "claude", Label: "Work", Number: 1, Models: []string{"default", "opus"}}
}

func (w *runWorld) agent(user int64, cli string) CodingAgent {
	w.t.Helper()
	list, err := w.svc.CodingAgents(context.Background(), w.ws, user)
	if err != nil || len(list.Agents) != 2 {
		w.t.Fatalf("agents = %+v %v", list, err)
	}
	for _, a := range list.Agents {
		if a.CLI == cli {
			return a
		}
	}
	w.t.Fatalf("no %s in %+v", cli, list)
	return CodingAgent{}
}

func (w *runWorld) propose(cli, model string) (Routine, error) {
	in := input("Proposed")
	in.Model.ModelID = model
	return w.svc.Propose(context.Background(), w.ws, w.bob, Proposal{Input: in, CLI: cli})
}

func (w *runWorld) wantUnavailable(err error, state string) {
	w.t.Helper()
	var coded *apierr.Error
	if !errors.As(err, &coded) || coded.Code != apierr.CodeRoutineCodingUnavailable || coded.Params["reason"] != state {
		w.t.Fatalf("err = %v, want %s", err, state)
	}
	var n int
	if err := w.db.QueryRow(`SELECT count(*) FROM routines`).Scan(&n); err != nil || n != 0 {
		w.t.Fatalf("%d routines saved, %v", n, err)
	}
}

func TestACodingAgentThatCannotRunSaysWhyAndIsNeverReplaced(t *testing.T) {
	deny := func(change string) func(*runWorld) {
		return func(w *runWorld) {
			w.coding(true, claudeAccount())
			w.exec(`INSERT INTO agent_policies (workspace_id, version, updated_at) VALUES (?, 1, '2026-12-01T00:00:00.000Z')`, w.ws)
			w.exec(`UPDATE agent_policies SET `+change+` WHERE workspace_id = ?`, w.ws)
		}
	}
	for name, tc := range map[string]struct {
		set    func(*runWorld)
		state  string
		reason string
	}{
		"no worker container":    {func(*runWorld) {}, CodingNoWorker, ""},
		"only shared accounts":   {func(w *runWorld) { w.coding(false) }, CodingSharedOnly, ""},
		"nothing connected":      {func(w *runWorld) { w.coding(true) }, CodingNotConnected, ""},
		"personal logins denied": {deny(`deny_personal_cli_logins = 1`), CodingDenied, string(agentpolicy.ReasonPersonalCLI)},
		"external tools denied":  {deny(`denied_classes = '["external"]'`), CodingDenied, string(agentpolicy.ReasonToolClass)},
		"no model permitted, and no account": {func(w *runWorld) {
			deny(`allowed_models = '["acme/inst"]'`)(w)
			w.coding(true)
		}, CodingDenied, string(agentpolicy.ReasonModel)},
		"one model permitted, and no account": {func(w *runWorld) {
			deny(`allowed_models = '["cli-claude/opus"]'`)(w)
			w.coding(true)
		}, CodingNotConnected, ""},
		"no model of the agent permitted": {deny(`allowed_models = '["acme/inst"]'`), CodingDenied, string(agentpolicy.ReasonModel)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunWorld(t)
			w.svc.SetPolicy(agentpolicy.New(w.db))
			tc.set(w)
			a := w.agent(w.bob, "claude")
			if a.State != tc.state || a.Reason != tc.reason || len(a.Accounts) != 0 || len(a.Models) != 0 {
				t.Fatalf("agent = %+v", a)
			}
			_, err := w.propose("claude", "")
			w.wantUnavailable(err, tc.state)
		})
	}
}

func TestOnlyTheOwnersAccountsAndPermittedModelsAreOffered(t *testing.T) {
	w := newRunWorld(t)
	w.svc.SetPolicy(agentpolicy.New(w.db))
	w.coding(true, claudeAccount())
	w.exec(`INSERT INTO agent_policies (workspace_id, version, updated_at, allowed_models) VALUES (?, 1, '2026-12-01T00:00:00.000Z', '["cli-claude/opus"]')`, w.ws)
	a := w.agent(w.bob, "claude")
	if a.State != CodingReady || len(a.Accounts) != 1 || a.Accounts[0] != (CodingAccount{Account: "claude.1", Label: "Work", Number: 1}) || len(a.Models) != 1 || a.Models[0] != "opus" {
		t.Fatalf("bob's = %+v", a)
	}
	if other := w.agent(w.ann, "claude"); other.State != CodingNotConnected || len(other.Accounts) != 0 {
		t.Fatalf("ann sees %+v", other)
	}
	_, err := w.propose("claude", "default")
	w.wantUnavailable(err, CodingDenied)
	r, err := w.propose("claude", "")
	if err != nil || r.Model != (Model{Provider: "cli-claude", ModelID: "opus"}) {
		t.Fatalf("proposed = %+v %v", r.Model, err)
	}
}

func TestAProposedCodingAgentDoesNothingUntilItsOwnerChoosesAndAccepts(t *testing.T) {
	w := newRunWorld(t)
	ctx := context.Background()
	w.svc.SetPolicy(agentpolicy.New(w.db))
	w.coding(true, claudeAccount())
	r, err := w.propose("claude", "")
	if err != nil || r.PausedAt == nil || r.AcceptedAt != nil || r.Model.Account != "" {
		t.Fatalf("proposed = %+v %v", r, err)
	}
	yes, title := false, "Renamed"
	assistant := auth.AssistantClient{User: w.bob, Token: auth.Token{WorkspaceID: w.ws, Assistant: &auth.AssistantGrant{Routines: true}}}
	for name, start := range map[string]func() error{
		"resume": func() error { _, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Paused: &yes}); return err },
		"resume and edit": func() error {
			_, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Paused: &yes, Title: &title})
			return err
		},
		"run now":           func() error { _, err := w.svc.RunNow(ctx, w.ws, w.bob, r.ID); return err },
		"an admin":          func() error { _, err := w.svc.SetEnabled(ctx, w.ws, w.ann, r.ID, true); return err },
		"assistant's start": func() error { _, err := w.svc.RequestAction(ctx, assistant, "activate_routine", r.ID); return err },
		"assistant's run":   func() error { _, err := w.svc.RequestAction(ctx, assistant, "run_routine", r.ID); return err },
	} {
		if err := start(); code(err) != apierr.CodeRoutineAcceptance {
			t.Errorf("%s = %v", name, err)
		}
	}
	accept := func(r Routine, m Model) error {
		return w.svc.tx(ctx, func(tx *sql.Tx) error { _, err := w.svc.accept(ctx, tx, w.ws, w.bob, r.ID, r.Version, m); return err })
	}
	if err := accept(r, r.Model); err == nil {
		t.Fatal("accepted with no account")
	}
	edited, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Title: &title})
	if err != nil || edited.PausedAt == nil || edited.Model != r.Model {
		t.Fatalf("edited = %+v %v", edited, err)
	}
	chosen := Model{Provider: "cli-claude", ModelID: "default", Account: "claude.1"}
	if _, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Model: &chosen, IfVersion: &r.Version}); code(err) != apierr.CodeRoutineChanged {
		t.Fatalf("an account chosen for the text before the edit = %v", err)
	}
	set, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Model: &chosen, IfVersion: &edited.Version})
	if err != nil || set.PausedAt == nil || set.AcceptedAt != nil {
		t.Fatalf("chosen = %+v %v", set, err)
	}
	if err := accept(set, chosen); err != nil {
		t.Fatal(err)
	}
	if on, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Paused: &yes}); err != nil || on.PausedAt != nil {
		t.Fatalf("resumed = %+v %v", on, err)
	}
	back := Model{Provider: "cli-claude", ModelID: "default"}
	if _, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Model: &back}); code(err) != apierr.CodeRoutineModelCLI {
		t.Fatalf("an owner's change to no account = %v", err)
	}
}
