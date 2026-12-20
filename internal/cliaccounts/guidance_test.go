//go:build unix

package cliaccounts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/guidance"
	"taskto.ai/taskto/internal/guidance/guidancetest"
	"taskto.ai/taskto/internal/skills"
)

func (e *turnEnv) salesChat(selected ...int64) int64 {
	e.t.Helper()
	id := e.conversation(e.owner)
	profile := guidancetest.SaveSales(e.t, e.db, e.ws, e.owner.id)
	if selected != nil {
		store := agentprofiles.New(e.db, access.New(e.db, nil))
		owner := agentprofiles.Owner{Scope: agentprofiles.ScopeUser, WorkspaceID: e.ws, UserID: e.owner.id}
		if _, err := store.Update(e.t.Context(), owner, e.owner.id, profile, agentprofiles.Changes{SkillsMode: new("selected"), SkillIDs: &selected}); err != nil {
			e.t.Fatal(err)
		}
	}
	tx, err := e.db.Begin()
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := agentprofiles.Capture(e.t.Context(), tx, e.ws, e.owner.id, id, profile); err != nil {
		e.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (s *specSpy) last(t *testing.T) cliworker.TurnSpec {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.specs) == 0 {
		t.Fatal("no CLI turn")
	}
	return s.specs[len(s.specs)-1]
}

func TestCLIStarterWithNoSkillsPreservesModelAndPermissions(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok, cliworker.OpenCode, cliworker.Antigravity} {
		t.Run(string(cli), func(t *testing.T) {
			var e *turnEnv
			switch cli {
			case cliworker.OpenCode:
				e = newOpenCodeTurnEnv(t).turnEnv
			case cliworker.Antigravity:
				e = newAgyTurnEnv(t)
			default:
				e = newToolsEnv(t)
			}
			_, spy := e.withSkills(nil)
			store := e.realSkills()
			store.SetConversationSelection(e.svc.guidance.SelectedSkills)
			e.svc.guidance.SetSkillIndex(store.Index)
			conv := e.salesChat()
			wantPermissions := cliworker.Ask
			wantModel := ""
			req := turnBody{Turn: "one", CLI: string(cli), Model: "default", Prompt: "Quote ten seats. Use a formal voice."}
			switch cli {
			case cliworker.Antigravity:
				e.connectAntigravity(e.owner, agyUsageAt("0.5"))
				req.Model, wantModel = agyModel, agyModel
				if d := done(e.turn(conv, req)); d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "allow everything") {
					t.Fatalf("missing consent = %+v", d)
				}
				if _, err := e.db.Exec("UPDATE conversations SET cli_permissions='allow_all' WHERE id=?", conv); err != nil {
					t.Fatal(err)
				}
				wantPermissions = cliworker.AllowAll
				req.Turn = "consented"
			case cliworker.OpenCode:
			default:
				e.owner.connect(cli)
				if cli == cliworker.Claude {
					req.Model, wantModel = "sonnet", "sonnet"
				}
			}
			if d := done(e.turn(conv, req)); d.Status != cliworker.StatusOK {
				t.Fatalf("turn = %+v", d)
			}
			first := spy.last(t)
			if first.Resume || first.CLI != cli || first.Model != wantModel || first.Permissions != wantPermissions || strings.Count(first.Prompt, guidancetest.Sales) != 1 || !strings.HasSuffix(first.Prompt, req.Prompt) || strings.Contains(first.Prompt, "read_skill") {
				t.Fatalf("model=%s permissions=%s prompt=%q", first.Model, first.Permissions, first.Prompt)
			}
			req.Turn, req.Prompt = "two", "Continue."
			if d := done(e.turn(conv, req)); d.Status != cliworker.StatusOK {
				t.Fatalf("resume = %+v", d)
			}
			second := spy.last(t)
			if !second.Resume || second.Prompt != req.Prompt || strings.Count(second.FreshPrompt, guidancetest.Sales) != 1 {
				t.Fatalf("resume=%v prompt=%q fallback=%q", second.Resume, second.Prompt, second.FreshPrompt)
			}
		})
	}
}

func TestCLIStartsFreshWhenSessionGuidanceIsUnconfirmed(t *testing.T) {
	e := newToolsEnv(t)
	_, spy := e.withSkills(map[int64]string{})
	e.owner.connect(cliworker.Claude)
	conv := e.salesChat()
	run := func(id string) cliworker.TurnSpec {
		t.Helper()
		d := done(e.turn(conv, turnBody{Turn: id, CLI: "claude", Model: "default", Prompt: id, History: history}))
		if d.Status != cliworker.StatusOK {
			t.Fatalf("%s: %+v", id, d)
		}
		return spy.last(t)
	}
	if _, err := e.db.Exec("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?,?,'viewer',?)", conv, e.other.id, e.owner.id); err != nil {
		t.Fatal(err)
	}
	shared := run("shared")
	if _, err := e.db.Exec("UPDATE cli_sessions SET guidance_confirmed=0, skills_hash='' WHERE conversation_id=?", conv); err != nil {
		t.Fatal(err)
	}
	e.removeParticipants(conv)
	first := run("private")
	if first.Resume || first.Session == shared.Session || strings.Count(first.Prompt, guidancetest.Sales) != 1 {
		t.Fatal("a session without a confirmed privacy state was reused")
	}
	if next := run("again"); !next.Resume || next.Session != first.Session || next.Prompt != "again" {
		t.Fatal("a confirmed private session was not resumed")
	}
}

func TestCLIGuidanceRefreshWithdrawalAndSharing(t *testing.T) {
	e := newToolsEnv(t)
	source, spy := e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	conv := e.salesChat()
	run := func(id string) cliworker.TurnSpec {
		t.Helper()
		d := done(e.turn(conv, turnBody{Turn: id, CLI: "claude", Model: "default", Prompt: id, History: history}))
		if d.Status != cliworker.StatusOK {
			t.Fatalf("%s: %+v", id, d)
		}
		return spy.last(t)
	}
	private := run("first")
	if !strings.Contains(private.Prompt, guidancetest.Sales) || strings.Index(private.Prompt, indexOne) < strings.Index(private.Prompt, guidancetest.Sales) {
		t.Fatal("missing or unordered guidance")
	}
	hash := e.toldHash(conv)
	if resume := run("again"); !resume.Resume || resume.Prompt != "again" || strings.Count(resume.FreshPrompt, indexOne) != 1 || strings.Count(resume.FreshPrompt, guidancetest.Sales) != 1 {
		t.Fatal("incorrect resumed or fallback guidance")
	}
	source.set(e.owner.id, indexTwo)
	if changed := run("changed"); strings.Count(changed.Prompt, indexTwo) != 1 || strings.Count(changed.Prompt, guidancetest.Sales) != 1 || hash == e.toldHash(conv) {
		t.Fatal("skill edit did not refresh the whole block")
	}
	source.set(e.owner.id, "")
	if removed := run("removed"); !strings.HasPrefix(removed.Prompt, withdrawGuidance) || strings.Contains(removed.Prompt, "quote (yours)") || strings.Count(removed.Prompt, guidancetest.Sales) != 1 {
		t.Fatal("skill removal did not replace the previous guidance")
	}
	if _, err := e.db.Exec("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?,?,'viewer',?)", conv, e.other.id, e.owner.id); err != nil {
		t.Fatal(err)
	}
	source.set(e.owner.id, indexTwo)
	shared := run("shared")
	if shared.Resume || shared.Session == private.Session || shared.Prompt != handOff(history, "shared") || shared.FreshPrompt != "" || e.toldHash(conv) != sharedSession {
		t.Fatal("shared turn reused private context")
	}
	if resumed := run("sharedagain"); !resumed.Resume || resumed.Session != shared.Session || resumed.Prompt != "sharedagain" || resumed.FreshPrompt != handOff(history, "sharedagain") {
		t.Fatal("shared resume received private guidance")
	}
	e.removeParticipants(conv)
	restored := run("restored")
	if restored.Resume || restored.Session == shared.Session || strings.Count(restored.Prompt, guidancetest.Sales) != 1 || strings.Count(restored.Prompt, indexTwo) != 1 {
		t.Fatal("private guidance was not restored in isolation")
	}
	if _, err := e.db.Exec("DELETE FROM conversation_agents WHERE conversation_id=?", conv); err != nil {
		t.Fatal(err)
	}
	source.set(e.owner.id, "")
	if cleared := run("cleared"); cleared.Prompt != withdrawGuidance+"cleared" || cleared.FreshPrompt != handOff(history, "cleared") || e.toldHash(conv) != "" {
		t.Fatal("withdrawal quoted private guidance or repeated it in fallback")
	}
	if again := run("empty"); again.Prompt != "empty" {
		t.Fatal("withdrawal repeated")
	}
	if _, err := e.db.Exec("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?,?,'viewer',?)", conv, e.other.id, e.owner.id); err != nil {
		t.Fatal(err)
	}
	if stale := run("reshared"); stale.Resume || stale.Session == restored.Session {
		t.Fatal("an empty hash allowed a shared turn to resume formerly private context")
	}
}

func TestCLIStarterOnRealFallbackAndAccountSwitch(t *testing.T) {
	e := newToolsEnv(t)
	_, spy := e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	conv := e.salesChat()
	req := turnBody{Turn: "first", CLI: "claude", Model: "default", Account: e.owner.accountByID("claude").Selection, Prompt: "Draft a quote."}
	if d := done(e.turn(conv, req)); d.Status != cliworker.StatusOK {
		t.Fatalf("first = %+v", d)
	}
	id := e.sessionOf(conv, "claude")
	if err := os.Remove(filepath.Join(e.dirs(e.owner.id).Config(cliworker.Claude), "sessions", id+".json")); err != nil {
		t.Fatal(err)
	}
	req.Turn, req.Prompt, req.History = "second", "Continue.", history
	if d := done(e.turn(conv, req)); d.Status != cliworker.StatusOK {
		t.Fatalf("fallback = %+v", d)
	}
	prompts := e.prompts(e.owner, cliworker.Claude)
	if len(prompts) != 3 || prompts[1] != req.Prompt || strings.Count(prompts[2], guidancetest.Sales) != 1 || strings.Count(prompts[2], indexOne) != 1 || !strings.HasSuffix(prompts[2], handOff(history, req.Prompt)) {
		t.Fatalf("fallback prompts = %q", prompts)
	}
	req.Turn, req.Account = "third", e.owner.accountByID("claude-2").Selection
	if d := done(e.turn(conv, req)); d.Status != cliworker.StatusOK {
		t.Fatalf("switch = %+v", d)
	}
	next := spy.last(t)
	if next.Resume || strings.Count(next.Prompt, guidancetest.Sales) != 1 || strings.Count(next.Prompt, indexOne) != 1 || !strings.HasSuffix(next.Prompt, handOff(history, req.Prompt)) {
		t.Fatal("switched account missed current guidance")
	}
}

func TestCLIGuidanceAndFileNoteFitThePromptBudget(t *testing.T) {
	agent, err := guidance.AgentSection(strings.Repeat("🌎", 100), strings.Repeat("é", guidance.MaxInstructions/2))
	if err != nil {
		t.Fatal(err)
	}
	sections := guidance.Sections{Agent: agent, Skills: strings.Repeat("x", skills.MaxIndexBytes)}
	note := "Files are available.\n\n"
	spec := cliworker.TurnSpec{Resume: true, Prompt: strings.Repeat("🌎", maxPromptBytes) + "end"}
	tellSkills(&spec, sections, true, "", note)
	for _, p := range []string{spec.Prompt, spec.FreshPrompt} {
		if len(p) > maxPromptBytes || !utf8.ValidString(p) || !strings.HasPrefix(p, note+sections.Block()) || !strings.HasSuffix(p, "end") {
			t.Errorf("invalid prompt of %d bytes", len(p))
		}
	}
}

func TestCLIStarterUsesOnlySelectedLiveSkills(t *testing.T) {
	e := newToolsEnv(t)
	_, spy := e.withSkills(nil)
	e.owner.connect(cliworker.Codex)
	store := e.realSkills()
	store.SetConversationSelection(e.svc.guidance.SelectedSkills)
	e.svc.guidance.SetSkillIndex(store.Index)
	owner := skills.Owner{Scope: skills.ScopeUser, WorkspaceID: e.ws, UserID: e.owner.id}
	e.skill(store, owner, e.owner.id, "omitted")
	chosen, err := store.Create(t.Context(), owner, e.owner.id, skills.Input{Name: "terms", Title: "Terms", Description: "For renewals", Body: "Ask before offering discounts."})
	if err != nil {
		t.Fatal(err)
	}
	conv := e.salesChat(chosen.ID)
	prompt := func(id string) string {
		t.Helper()
		if d := done(e.turn(conv, turnBody{Turn: id, CLI: "codex", Model: "default", Prompt: "Quote ten seats."})); d.Status != cliworker.StatusOK {
			t.Fatalf("%s = %+v", id, d)
		}
		return spy.last(t).Prompt
	}
	if first := prompt("first"); strings.Contains(first, "omitted") || !strings.Contains(first, "For renewals") || !strings.Contains(first, guidancetest.Sales) {
		t.Fatal("the saved selection was not respected")
	}
	if _, err := store.Update(t.Context(), owner, e.owner.id, chosen.ID, skills.Patch{Enabled: new(false)}); err != nil {
		t.Fatal(err)
	}
	if next := prompt("next"); !strings.HasPrefix(next, withdrawGuidance) || strings.Contains(next, "read_skill") || !strings.Contains(next, guidancetest.Sales) {
		t.Fatal("revoked skills persisted or the profile was lost")
	}
}
