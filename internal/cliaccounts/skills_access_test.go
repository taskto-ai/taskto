//go:build unix

package cliaccounts

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/skills"
)

const disabledAt = `2026-01-01T00:00:00.000Z`

type skillWindow struct {
	store *skills.Store
	once  sync.Once
	reads int
	mu    sync.Mutex
	open  func()
}

func (w *skillWindow) index(ctx context.Context, workspace, user, conversation int64) string {
	index := w.store.Index(ctx, workspace, user, conversation)
	w.mu.Lock()
	w.reads++
	w.mu.Unlock()
	w.once.Do(w.open)
	return index
}

func (e *turnEnv) realSkills() *skills.Store {
	e.t.Helper()
	return skills.New(e.db, access.New(e.db, nil)).WithPolicy(agentpolicy.New(e.db))
}

func (e *turnEnv) skill(store *skills.Store, o skills.Owner, actor int64, name string) {
	e.t.Helper()
	_, err := store.Create(context.Background(), o, actor, skills.Input{
		Name: name, Title: "Title of " + name, Description: "when to use " + name, Body: "# " + name,
	})
	if err != nil {
		e.t.Fatalf("create %s: %v", name, err)
	}
}

func (e *turnEnv) ownersSkills(store *skills.Store) (team int64) {
	e.t.Helper()
	e.skill(store, skills.Owner{Scope: skills.ScopeUser, WorkspaceID: e.ws, UserID: e.owner.id}, e.owner.id, "quote")
	if err := e.db.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, e.ws).Scan(&team); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, team, e.owner.id); err != nil {
		e.t.Fatal(err)
	}
	var generation int64
	if err := e.db.QueryRow(`SELECT generation FROM spaces WHERE id = ?`, team).Scan(&generation); err != nil {
		e.t.Fatal(err)
	}
	e.skill(store, skills.Owner{Scope: skills.ScopeSpace, WorkspaceID: e.ws, SpaceID: team, SpaceGeneration: generation}, e.owner.id, "team-way")
	return team
}

func (e *turnEnv) toldHash(conversation int64) string {
	e.t.Helper()
	var hash string
	if err := e.db.QueryRow(`SELECT skills_hash FROM cli_sessions WHERE conversation_id = ?`, conversation).Scan(&hash); err != nil {
		e.t.Fatal(err)
	}
	return hash
}

func TestACLITurnCarriesNoSkillTheOwnerLostBetweenTheReadAndTheStart(t *testing.T) {
	cases := map[string]struct {
		lose func(e *turnEnv, team int64)
		want func(t *testing.T, prompt string)
	}{
		"the owner is disabled": {
			lose: func(e *turnEnv, _ int64) {
				if _, err := e.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, disabledAt, e.owner.id); err != nil {
					t.Fatal(err)
				}
			},
			want: func(t *testing.T, prompt string) {
				if prompt != "write the quote" {
					t.Errorf("a disabled owner's turn carries %q", prompt)
				}
			},
		},
		"the owner leaves the workspace": {
			lose: func(e *turnEnv, _ int64) {
				if _, err := e.db.Exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, e.ws, e.owner.id); err != nil {
					t.Fatal(err)
				}
			},
			want: func(t *testing.T, prompt string) {
				if prompt != "write the quote" {
					t.Errorf("a removed member's turn carries %q", prompt)
				}
			},
		},
		"the owner leaves a shared space": {
			lose: func(e *turnEnv, team int64) {
				if _, err := e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, team, e.owner.id); err != nil {
					t.Fatal(err)
				}
			},
			want: func(t *testing.T, prompt string) {
				if strings.Contains(prompt, "team-way") || !strings.Contains(prompt, "quote (yours)") || !strings.HasSuffix(prompt, "write the quote") {
					t.Errorf("a turn of an owner who left the space carries %q", prompt)
				}
			},
		},
		"the policy denies the space": {
			lose: func(e *turnEnv, team int64) {
				policytest.PutDeniedSpaces(t, e.db, agentpolicy.New(e.db), e.ws, e.owner.id, team)
			},
			want: func(t *testing.T, prompt string) {
				if strings.Contains(prompt, "team-way") || !strings.Contains(prompt, "quote (yours)") || !strings.HasSuffix(prompt, "write the quote") {
					t.Errorf("a turn on a space the policy denies carries %q", prompt)
				}
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newToolsEnv(t)
			e.owner.connect(cliworker.Claude)
			store := e.realSkills()
			team := e.ownersSkills(store)
			win := &skillWindow{store: store, open: func() { tc.lose(e, team) }}
			e.svc.SetSkillIndex(win.index)
			conv := e.conversation(e.owner)

			e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "write the quote"})

			prompts := e.prompts(e.owner, cliworker.Claude)
			if len(prompts) != 1 {
				t.Fatalf("prompts = %q", prompts)
			}
			tc.want(t, prompts[0])
			final := ""
			if i := strings.Index(prompts[0], skills.IndexPreamble); i >= 0 {
				final = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(prompts[0], skills.IndexPreamble), "write the quote"), "\n")
			}
			if got := e.toldHash(conv); got != skillsHash(final) {
				t.Errorf("the session is recorded as told %q, but the turn carried %q", got, final)
			}
		})
	}
}

func TestAnIndexThatChangesOnEveryReadEndsWithNoIndexAfterAFewReads(t *testing.T) {
	e := newToolsEnv(t)
	e.owner.connect(cliworker.Claude)
	var mu sync.Mutex
	reads := 0
	e.svc.SetSkillIndex(func(context.Context, int64, int64, int64) string {
		mu.Lock()
		defer mu.Unlock()
		reads++
		if reads > 20 {
			return ""
		}
		return fmt.Sprintf("- read-%d (yours): T. D.\n", reads)
	})
	conv := e.conversation(e.owner)

	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "write the quote"})

	prompts := e.prompts(e.owner, cliworker.Claude)
	if len(prompts) != 1 || prompts[0] != "write the quote" {
		t.Errorf("a turn whose index never settled carries %q", prompts)
	}
	mu.Lock()
	defer mu.Unlock()
	if reads != maxIndexReads+1 {
		t.Errorf("the index was read %d times, want %d", reads, maxIndexReads+1)
	}
	if got := e.toldHash(conv); got != "" {
		t.Errorf("the session is recorded as told %q", got)
	}
}
