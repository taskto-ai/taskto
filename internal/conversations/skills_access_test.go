package conversations

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/skills"
)

const disabledAt = `2026-01-01T00:00:00.000Z`

func (e *env) ownersSkills(ws, owner int64) (team int64) {
	e.t.Helper()
	store := skills.New(e.db, access.New(e.db, nil)).WithPolicy(agentpolicy.New(e.db))
	make := func(o skills.Owner, name string) {
		e.t.Helper()
		_, err := store.Create(context.Background(), o, owner, skills.Input{
			Name: name, Title: "Title of " + name, Description: "when to use " + name, Body: "# " + name,
		})
		if err != nil {
			e.t.Fatalf("create %s: %v", name, err)
		}
	}
	make(skills.Owner{Scope: skills.ScopeUser, WorkspaceID: ws, UserID: owner}, "quote")
	if err := e.db.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Team') RETURNING id`, ws).Scan(&team); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, team, owner); err != nil {
		e.t.Fatal(err)
	}
	var generation int64
	if err := e.db.QueryRow(`SELECT generation FROM spaces WHERE id = ?`, team).Scan(&generation); err != nil {
		e.t.Fatal(err)
	}
	make(skills.Owner{Scope: skills.ScopeSpace, WorkspaceID: ws, SpaceID: team, SpaceGeneration: generation}, "team-way")
	e.svc.SetCapabilities(func(id, agentID int64) string { return fmt.Sprintf("cap-%d-%d", id, agentID) })
	e.svc.SetSkillIndex(store.Index)
	return team
}

type loss struct {
	name string
	lose func(e *env, ws, owner, team int64)
	want func(t *testing.T, carried string)
}

func losses() []loss {
	return []loss{
		{
			name: "the owner is disabled",
			lose: func(e *env, _, owner, _ int64) {
				if _, err := e.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, disabledAt, owner); err != nil {
					e.t.Fatal(err)
				}
			},
			want: func(t *testing.T, carried string) {
				if carried != "" {
					t.Errorf("a disabled owner's turn carries %q", carried)
				}
			},
		},
		{
			name: "the owner leaves the workspace",
			lose: func(e *env, ws, owner, _ int64) {
				if _, err := e.db.Exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, ws, owner); err != nil {
					e.t.Fatal(err)
				}
			},
			want: func(t *testing.T, carried string) {
				if carried != "" {
					t.Errorf("a removed member's turn carries %q", carried)
				}
			},
		},
		{
			name: "the owner leaves a shared space",
			lose: func(e *env, _, owner, team int64) {
				if _, err := e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, team, owner); err != nil {
					e.t.Fatal(err)
				}
			},
			want: func(t *testing.T, carried string) {
				if strings.Contains(carried, "team-way") || !strings.Contains(carried, "quote (yours)") {
					t.Errorf("a turn of an owner who left the space carries %q", carried)
				}
			},
		},
		{
			name: "the policy denies the space",
			lose: func(e *env, ws, owner, team int64) {
				policytest.PutDeniedSpaces(e.t, e.db, agentpolicy.New(e.db), ws, owner, team)
			},
			want: func(t *testing.T, carried string) {
				if strings.Contains(carried, "team-way") || !strings.Contains(carried, "quote (yours)") {
					t.Errorf("a turn on a space the policy denies carries %q", carried)
				}
			},
		},
	}
}

func once(fired *atomic.Bool, f func()) func() {
	var once sync.Once
	return func() { once.Do(func() { fired.Store(true); f() }) }
}

func TestASendCarriesNoSkillTheOwnerLostAfterTheyWereFirstRead(t *testing.T) {
	for _, tc := range losses() {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			team := e.ownersSkills(ws, owner.id)
			c := owner.create(ws, nil)
			if _, err := e.db.Exec(`UPDATE conversations SET usage_mark = NULL WHERE id = ?`, c.ID); err != nil {
				t.Fatal(err)
			}
			var fired atomic.Bool
			e.rt.mu.Lock()
			e.rt.onEntries = once(&fired, func() { tc.lose(e, ws, owner.id, team) })
			e.rt.mu.Unlock()

			owner.do(http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})

			e.rt.mu.Lock()
			inputs := e.rt.inputs[c.agentIDForTest(t, e)]
			e.rt.mu.Unlock()
			if !fired.Load() {
				t.Fatal("the loss never happened between the read and the submit")
			}
			if len(inputs) != 1 {
				t.Fatalf("%d inputs submitted", len(inputs))
			}
			tc.want(t, inputs[0].Skills)
		})
	}
}

func TestAServerStartedTurnCarriesNoSkillTheOwnerLostAfterTheyWereFirstRead(t *testing.T) {
	for _, tc := range losses() {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			team := e.ownersSkills(ws, owner.id)
			var fired atomic.Bool
			e.rt.mu.Lock()
			e.rt.onEntries = once(&fired, func() { tc.lose(e, ws, owner.id, team) })
			e.rt.mu.Unlock()

			started, err := e.svc.Start(context.Background(), Start{
				Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "lost-access"}, Title: "T", Prompt: "Go.", Tools: true,
			})

			e.rt.mu.Lock()
			defer e.rt.mu.Unlock()
			if !fired.Load() {
				t.Fatal("the loss never happened between the read and the submit")
			}
			if err != nil {
				for _, inputs := range e.rt.inputs {
					if len(inputs) != 0 {
						t.Errorf("a refused start still submitted %d inputs", len(inputs))
					}
				}
				return
			}
			inputs := e.rt.inputs[started.Conversation.agentID]
			if len(inputs) != 1 {
				t.Fatalf("%d inputs submitted", len(inputs))
			}
			tc.want(t, inputs[0].Skills)
		})
	}
}
