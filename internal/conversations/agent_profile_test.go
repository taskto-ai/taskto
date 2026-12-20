package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/agentrt"
)

func (e *env) agentProfile(ws, owner int64, scope string) int64 {
	e.t.Helper()
	var person, space, generation int64
	switch scope {
	case "user":
		person = owner
	case "space":
		if err := e.db.QueryRow("INSERT INTO spaces(workspace_id,kind,name) VALUES (?,'shared','Team') RETURNING id", ws).Scan(&space); err != nil {
			e.t.Fatal(err)
		}
		if _, err := e.db.Exec("INSERT INTO space_members(space_id,user_id,role) VALUES (?,?,'viewer')", space, owner); err != nil {
			e.t.Fatal(err)
		}
		if err := e.db.QueryRow("SELECT generation FROM spaces WHERE id=?", space).Scan(&generation); err != nil {
			e.t.Fatal(err)
		}
	}
	var id int64
	if err := e.db.QueryRow(`INSERT INTO agent_profiles(workspace_id,scope,user_id,space_id,space_generation,name,title,icon,description,instructions,skills_mode)
		VALUES (?,?,?,?,?,'sales-assistant','Sales assistant','file','Quotes','Use the saved voice.','selected') RETURNING id`,
		ws, scope, nullableID(person), nullableID(space), nullableID(generation)).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestAgentProfileIsCapturedOnceAndPrivateAcrossShares(t *testing.T) {
	for _, scope := range []string{"user", "space", "workspace"} {
		t.Run(scope, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			viewer := e.invite(owner, ws, "viewer@example.com")
			participant := e.invite(owner, ws, "participant@example.com")
			profile := e.agentProfile(ws, owner.id, scope)
			c := owner.create(ws, map[string]any{"agent_id": profile, "model": modelRef{Provider: defaultModel.Provider, ModelID: defaultModel.ModelID}})
			one := path(ws, fmt.Sprintf("/%d", c.ID))
			badge := func(a *ConversationAgent) {
				t.Helper()
				if a == nil || a.ID != profile || a.Name != "sales-assistant" || a.Icon != "file" || a.Title != "Sales assistant" || a.Scope != scope || (a.SpaceID != 0) != (scope == "space") || a.AgentGuidance != nil {
					t.Fatalf("badge %+v", a)
				}
			}
			badge(c.Agent)
			badge(listOf(t, owner, ws, "")[0].Agent)
			badge(listOf(t, owner, ws, "/recent")[0].Agent)
			if e.rt.created[0] != defaultModel || c.agentIDForTest(t, e) == profile {
				t.Fatal("model or runtime identity changed")
			}
			owner.expectCode(400, "invalid_json", "POST", one+"/messages", map[string]any{"content": "Switch", "agent_id": profile})
			owner.expectCode(400, "invalid_json", "PATCH", one, map[string]any{"agent_id": profile})
			detail := func(wantID int64) {
				t.Helper()
				a := decode[ConversationDetail](t, owner.expect(200, "GET", one, nil)).Agent
				if a == nil || a.ID != wantID || a.Title != "Sales assistant" || a.AgentGuidance == nil || a.Instructions != "Use the saved voice." || a.SkillsMode != "selected" || a.SkillIDs == nil || len(a.SkillIDs) != 0 {
					t.Fatalf("detail %+v", a)
				}
			}
			checkTurn := func(user int64, private bool) {
				t.Helper()
				a, ok, err := e.svc.AgentForTurn(t.Context(), ws, user, c.ID)
				if err != nil || ok != private || (a != nil) != private || a != nil && a.Instructions != "Use the saved voice." {
					t.Fatalf("agent for user %d = %+v, %t, %v", user, a, ok, err)
				}
			}
			detail(profile)
			checkTurn(owner.id, true)
			checkTurn(viewer.id, false)
			if _, err := e.db.Exec("UPDATE agent_profiles SET title='Changed', instructions='New voice', enabled=0, skills_mode='all'"); err != nil {
				t.Fatal(err)
			}
			detail(profile)
			member := func(c *client) string { return fmt.Sprintf("%s/members/%d", one, c.id) }
			for _, share := range []struct {
				guest *client
				role  string
			}{{viewer, RoleViewer}, {participant, RoleParticipant}} {
				owner.expect(200, "PUT", member(share.guest), map[string]string{"role": share.role})
				checkTurn(owner.id, false)
				checkTurn(share.guest.id, false)
				detail(profile)
				for _, url := range []string{one, path(ws, "?shared=true")} {
					raw := share.guest.expect(200, "GET", url, nil).Body.String()
					for _, word := range []string{`"agent"`, "sales-assistant", "saved voice", "skills_mode", "skill_ids"} {
						if strings.Contains(raw, word) {
							t.Fatalf("%s saw %q in %s", share.role, word, raw)
						}
					}
				}
			}
			if _, err := e.db.Exec("DELETE FROM agent_profiles"); err != nil {
				t.Fatal(err)
			}
			detail(0)
			owner.expect(204, "DELETE", member(participant), nil)
			checkTurn(owner.id, false)
			owner.expect(204, "DELETE", member(viewer), nil)
			owner.expect(202, "POST", one+"/messages", map[string]string{"content": "Again"})
			checkTurn(owner.id, true)
		})
	}
}

func TestUnavailableAgentProfileRefusedByCreateAndStart(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	personal := e.agentProfile(ws, owner.id, "user")
	team := e.agentProfile(ws, owner.id, "space")
	disabled := e.agentProfile(ws, owner.id, "workspace")
	if _, err := e.db.Exec("UPDATE agent_profiles SET enabled=0 WHERE id=?", disabled); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{personal, team, disabled, 9999, -1} {
		member.expectCode(404, "agent_profile_not_found", "POST", path(ws, ""), map[string]any{"agent_id": id})
		st := guardedStart(member, ws, nil)
		st.AgentProfileID = id
		if _, err := e.svc.Start(t.Context(), st); !errors.Is(err, agentprofiles.ErrNotFound) {
			t.Fatalf("start with %d: %v", id, err)
		}
	}
	member.expectCode(404, "agent_profile_not_found", "POST", path(ws, ""), map[string]any{"agent_id": 0})
	if len(e.rt.created) != 0 || e.count("SELECT count(*) FROM conversations") != 0 {
		t.Fatal("created a chat for a refused selection")
	}
	plain := owner.create(ws, nil)
	if a, ok, err := e.svc.AgentForTurn(t.Context(), ws, owner.id, plain.ID); err != nil || !ok || a != nil || plain.Agent != nil {
		t.Fatalf("standard assistant %+v, %t, %v", a, ok, err)
	}
}

func TestStartRechecksAgentAndReusesTheSnapshotOnRetry(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	profile := e.agentProfile(ws, owner.id, "user")
	st := guardedStart(owner, ws, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE agent_profiles SET enabled=0")
		return err
	})
	rt := &trashRuntime{fakeRuntime: e.rt}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	st.AgentProfileID = profile
	if _, err := e.svc.Start(t.Context(), st); !errors.Is(err, agentprofiles.ErrNotFound) || e.linked(st.Origin.Key) != 0 || len(e.rt.inputs) != 0 {
		t.Fatalf("changed before capture: %v", err)
	}
	if len(rt.retired) != 1 || !slices.Equal(rt.retired, rt.purged) {
		t.Fatalf("refused allocation: retired %v, purged %v", rt.retired, rt.purged)
	}
	st.Guard = nil
	st.Model = agentrt.ModelRef{Provider: "script", ModelID: "script-2"}
	first, err := e.svc.Start(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	if first.Conversation.agentID == rt.retired[0] || e.rt.models[first.Conversation.agentID] != st.Model {
		t.Fatal("retry used the refused allocation or its model")
	}
	if _, err = e.db.Exec("DELETE FROM agent_profiles"); err != nil {
		t.Fatal(err)
	}
	st.AgentProfileID = 999
	again, err := e.svc.Start(t.Context(), st)
	if err != nil || again.Conversation.ID != first.Conversation.ID || again.Submission != first.Submission {
		t.Fatalf("retry = %+v, %v", again, err)
	}
	if a, ok, err := e.svc.AgentForTurn(t.Context(), ws, owner.id, again.Conversation.ID); err != nil || !ok || a == nil || a.ID != 0 || a.Instructions != "Use the saved voice." {
		t.Fatalf("retry snapshot %+v, %v", a, err)
	}
}

func TestProfileRetryWithoutCleanupReusesOnlyTheSameModel(t *testing.T) {
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprintf("change=%t", change), func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			st := guardedStart(owner, ws, func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, "UPDATE agent_profiles SET enabled=0")
				return err
			})
			st.AgentProfileID = e.agentProfile(ws, owner.id, "user")
			st.Model = defaultModel
			if _, err := e.svc.Start(t.Context(), st); !errors.Is(err, agentprofiles.ErrNotFound) {
				t.Fatal(err)
			}
			st.Guard = nil
			want := 1
			if change {
				st.Model.ModelID = "script-2"
				want = 2
			}
			got, err := e.svc.Start(t.Context(), st)
			if err != nil {
				t.Fatal(err)
			}
			if len(e.rt.created) != want || e.rt.models[got.Conversation.agentID] != st.Model || e.turnsSubmitted() != 1 {
				t.Fatalf("runtime allocations %v, submitted to %d", e.rt.created, got.Conversation.agentID)
			}
		})
	}
}

func TestPrivateChildInheritsTheCapturedAgentAfterProfileDeletion(t *testing.T) {
	f := newChildEnv(t)
	f.exec(`INSERT INTO conversation_agents(conversation_id,scope,name,title,icon,instructions,skills_mode,skill_ids)
		VALUES (?,'user','writer','Writer','file','Saved instructions','selected','[42,17]')`, f.p.Conversation)
	child := f.queue("reports")
	f.tick()
	runtimeID := f.expect(child, "running")
	var id int64
	if err := f.db.QueryRow("SELECT id FROM conversations WHERE agent_id=?", runtimeID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	a, ok, err := f.svc.AgentForTurn(t.Context(), f.p.Workspace, f.p.User, id)
	if err != nil || !ok || a == nil || a.ID != 0 || a.Name != "writer" || a.Instructions != "Saved instructions" || a.SkillsMode != "selected" || !slices.Equal(a.SkillIDs, []int64{42, 17}) {
		t.Fatalf("child agent %+v, %v", a, err)
	}
}

type disableAgentOnCreate struct {
	*trashRuntime
	disable func()
}

func (rt *disableAgentOnCreate) CreateConversationOn(ctx context.Context, model agentrt.ModelRef) (int64, error) {
	rt.disable()
	return rt.fakeRuntime.CreateConversationOn(ctx, model)
}

func TestProfileLossDuringRuntimeCreationRollsBackAndCleansUp(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	profile := e.agentProfile(ws, owner.id, "workspace")
	rt := &disableAgentOnCreate{&trashRuntime{fakeRuntime: e.rt}, func() {
		if _, err := e.db.Exec("UPDATE agent_profiles SET enabled=0"); err != nil {
			t.Fatal(err)
		}
	}}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	owner.expectCode(404, "agent_profile_not_found", "POST", path(ws, ""), map[string]any{"agent_id": profile})
	if e.count("SELECT count(*) FROM conversations") != 0 || len(rt.purged) != 1 || !slices.Equal(rt.purged, rt.retired) {
		t.Fatal("refused chat survived")
	}
}
