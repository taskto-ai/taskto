package agenttools

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/chatprefs"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

var backupModel = map[string]any{"provider": "backup", "model_id": "b-1"}

func (w *world) chats() *conversations.Service {
	chats := conversations.New(w.db, nil)
	chats.SetPolicy(agentpolicy.New(w.db))
	chats.SetContinueModels(func(context.Context, conversations.Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		return []providers.Choice{{Provider: "backup", Name: "Backup", Models: []providers.ModelChoice{{ID: "b-1", Name: "B1", Effort: true}}}}, nil
	})
	return chats
}

func (w *world) savedAgent(ws, owner int64) int64 {
	return w.insert(`INSERT INTO agent_profiles(workspace_id,scope,user_id,name,title,icon,description,instructions,skills_mode)
		VALUES (?,'user',?,'sales','Sales','file','Quotes','Use the saved voice.','all') RETURNING id`, ws, owner)
}

func (w *world) chatDefaults(conv int64) map[string]any {
	w.t.Helper()
	return w.ok(conv, "show_settings", map[string]any{})["chat_defaults"].(map[string]any)
}

func (w *world) changeChats(conv int64, change map[string]any) map[string]any {
	w.t.Helper()
	return w.ok(conv, "update_my_settings", map[string]any{"chat_defaults": change})["chat_defaults"].(map[string]any)
}

func (w *world) everyPreference() string {
	w.t.Helper()
	var all string
	if err := w.db.QueryRow(`SELECT coalesce((SELECT json_group_array(json_array(workspace_id, user_id, agent_profile_id, provider, model_id, effort, agent_activity, cli_permissions)) FROM chat_preferences), '')
		|| (SELECT json_group_array(json_array(id, locale, time_zone)) FROM users)`).Scan(&all); err != nil {
		w.t.Fatal(err)
	}
	return all
}

func TestChatDefaultsAreReadChangedInPartAndCleared(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	agent := w.savedAgent(w.one, w.bob)
	shown := w.chatDefaults(w.bobConv)
	if shown["agent_id"] != nil || shown["model"] != nil || shown["effort"] != nil || shown["agent_activity"] != "collapsed" || shown["cli_permissions"] != "ask" {
		t.Fatalf("with nothing saved: %v", shown)
	}
	both := w.ok(w.bobConv, "update_my_settings", map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"agent_id": agent, "model": backupModel, "effort": "high"}})
	if both["mine"].(map[string]any)["locale"] != "pt-BR" || id(both["chat_defaults"].(map[string]any)["agent_id"]) != agent {
		t.Fatalf("the account and the chats together: %v", both)
	}
	if len(windows.sent) != 1 || windows.sent[0] != (sentToWindows{w.one, w.bob, "settings", ""}) {
		t.Fatalf("the open windows were told %v", windows.sent)
	}
	part := w.changeChats(w.bobConv, map[string]any{"agent_activity": "hidden"})
	if id(part["agent_id"]) != agent || part["effort"] != "high" || part["agent_activity"] != "hidden" {
		t.Fatalf("after the activity alone: %v", part)
	}
	shown = w.chatDefaults(w.bobConv)
	effective := shown["effective"].(map[string]any)
	if model := effective["model"].(map[string]any); model["model_id"] != "b-1" || effective["effort"] != "high" || id(effective["agent_id"]) != agent || len(effective["notes"].([]any)) != 0 {
		t.Fatalf("in effect: %v", effective)
	}
	w.exec(`UPDATE agent_profiles SET enabled = 0 WHERE id = ?`, agent)
	if notes := w.chatDefaults(w.bobConv)["effective"].(map[string]any)["notes"].([]any); len(notes) != 1 || notes[0] != "agent_unavailable" {
		t.Fatalf("notes of an agent that is off: %v", notes)
	}
	cleared := w.changeChats(w.bobConv, map[string]any{"agent_id": nil, "model": nil, "agent_activity": nil})
	if cleared["agent_id"] != nil || cleared["model"] != nil || cleared["effort"] != "high" || cleared["agent_activity"] != "collapsed" {
		t.Fatalf("after clearing: %v", cleared)
	}
}

func TestARefusedChatDefaultChangesNothingOfTheCall(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	hers := w.savedAgent(w.one, w.alice)
	w.changeChats(w.bobConv, map[string]any{"effort": "low"})
	windows.sent = nil
	before := w.everyPreference()
	for name, c := range map[string]struct {
		status int
		code   apierr.Code
		args   map[string]any
	}{
		"a bad language":           {http.StatusBadRequest, apierr.CodeLocaleInvalid, map[string]any{"locale": "not a tag", "chat_defaults": map[string]any{"effort": "high"}}},
		"another person's agent":   {http.StatusNotFound, apierr.CodeAgentProfileNotFound, map[string]any{"locale": "pt-BR", "time_zone": "America/Sao_Paulo", "chat_defaults": map[string]any{"agent_id": hers, "effort": "high"}}},
		"another person's model":   {http.StatusBadRequest, apierr.CodeModelUnknown, map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"model": map[string]any{"provider": "u999-x", "model_id": "m"}}}},
		"a model that can't run":   {http.StatusConflict, apierr.CodeModelUnavailable, map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"model": map[string]any{"provider": "backup", "model_id": "gone"}}}},
		"a value not in the list":  {http.StatusBadRequest, "", map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"effort": "extreme"}}},
		"an unknown field":         {http.StatusBadRequest, "", map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"effort": "high", "user_id": w.alice}}},
		"no field of the defaults": {http.StatusBadRequest, "", map[string]any{"chat_defaults": map[string]any{}}},
	} {
		if out := w.status(c.status, w.bobConv, "update_my_settings", c.args); c.code != "" && out["code"] != string(c.code) {
			t.Errorf("%s: %v, want %s", name, out, c.code)
		}
	}
	w.exec(`CREATE TRIGGER fail_save BEFORE UPDATE ON chat_preferences BEGIN SELECT RAISE(ABORT, 'no save'); END`)
	w.status(http.StatusInternalServerError, w.bobConv, "update_my_settings", map[string]any{"locale": "pt-BR", "time_zone": "America/Sao_Paulo", "chat_defaults": map[string]any{"effort": "high"}})
	if after := w.everyPreference(); after != before || len(windows.sent) != 0 {
		t.Fatalf("a refused call changed something or told the windows %v:\n%s\n%s", windows.sent, before, after)
	}
}

func TestAModelThePolicyDeniesIsRefusedAsADefault(t *testing.T) {
	w := newWorld(t)
	w.control()
	models, none, off, owner, spaces := []string{"backup/other"}, []string{}, false, "owner_may", []agentpolicy.SpaceRef{}
	version := int64(0)
	if _, _, err := w.policy().Save(context.Background(), w.one, w.alice, agentpolicy.Update{Version: &version, DeniedClasses: &none, ApprovalClasses: &none,
		AllowedModels: &models, DenyPersonalProviders: &off, DenyPersonalCLILogins: &off, AllowAll: &owner, DeniedSpaces: &spaces}); err != nil {
		t.Fatal(err)
	}
	before := w.everyPreference()
	out := w.status(http.StatusForbidden, w.bobConv, "update_my_settings", map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"model": backupModel}})
	if out["code"] != string(apierr.CodeAgentPolicyModelDenied) || w.everyPreference() != before {
		t.Fatalf("a denied model: %v", out)
	}
}

func TestNoToolSetsTheDefaultPermission(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	before := w.everyPreference()
	token := Caller{Workspace: w.one, User: w.bob, Token: "laptop", AppControl: true}
	chat := Caller{Workspace: w.one, User: w.bob, Conversation: w.bobConv, Chat: true}
	for name, args := range map[string]map[string]any{
		"with valid fields":   {"locale": "pt-BR", "chat_defaults": map[string]any{"effort": "high", "cli_permissions": "allow_all"}},
		"alone":               {"chat_defaults": map[string]any{"cli_permissions": "allow_all"}},
		"asking":              {"chat_defaults": map[string]any{"effort": "high", "cli_permissions": "ask"}},
		"cleared":             {"chat_defaults": map[string]any{"effort": "high", "cli_permissions": nil}},
		"beside the defaults": {"locale": "pt-BR", "cli_permissions": "allow_all"},
	} {
		for _, c := range []Caller{token, chat} {
			if refusal := w.refused(c, "update_my_settings", args); refusal != defaultPermissionRefusal {
				t.Errorf("%s: %d %s", name, refusal.Status, refusal.Message)
			}
		}
		w.status(http.StatusForbidden, w.bobConv, "update_my_settings", args)
	}
	if w.everyPreference() != before || len(windows.sent) != 0 {
		t.Fatalf("a refused permission changed something or told the windows %v", windows.sent)
	}
	w.exec(`INSERT INTO chat_preferences (workspace_id, user_id, cli_permissions) VALUES (?, ?, 'allow_all')`, w.one, w.bob)
	if shown := w.chatDefaults(w.bobConv); shown["cli_permissions"] != "allow_all" || shown["effective"].(map[string]any)["cli_permissions"] != "allow_all" {
		t.Fatalf("the person's own choice is read: %v", shown)
	}
	if kept := w.changeChats(w.bobConv, map[string]any{"effort": "low"}); kept["cli_permissions"] != "allow_all" {
		t.Fatalf("another change touched the permission: %v", kept)
	}
	for _, d := range Definitions() {
		if d.Name == "update_my_settings" && containsKey(d.InputSchema, "cli_permissions") {
			t.Fatal("update_my_settings offers the default permission")
		}
	}
}

func containsKey(raw json.RawMessage, key string) bool {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return false
	}
	for k, v := range object {
		if k == key || containsKey(v, key) {
			return true
		}
	}
	return false
}

func TestChatDefaultsAreThePersonsOwnInOneWorkspace(t *testing.T) {
	w := newWorld(t)
	w.control()
	w.changeChats(w.aliceConv, map[string]any{"effort": "high", "agent_activity": "hidden"})
	for name, conv := range map[string]int64{"another member": w.bobConv, "the same person in another workspace": w.aliceConv2} {
		if shown := w.chatDefaults(conv); shown["effort"] != nil || shown["agent_activity"] != "collapsed" {
			t.Fatalf("%s reads %v", name, shown)
		}
		w.changeChats(conv, map[string]any{"effort": "low"})
		if shown := w.chatDefaults(w.aliceConv); shown["effort"] != "high" || shown["agent_activity"] != "hidden" {
			t.Fatalf("a change by %s reached %v", name, shown)
		}
	}
	before := w.everyPreference()
	outsider := Caller{Workspace: w.one, User: w.carol, Token: "laptop", AppControl: true}
	for name, args := range map[string]map[string]any{"show_settings": {}, "update_my_settings": {"chat_defaults": map[string]any{"effort": "low"}}} {
		if refusal := w.refused(outsider, name, args); refusal.Status != http.StatusNotFound {
			t.Fatalf("%s by someone who is no member: %d", name, refusal.Status)
		}
	}
	if w.everyPreference() != before {
		t.Fatal("an outsider changed something")
	}
}

type chatsThatLose struct {
	*conversations.Service
	lose func()
}

func (c chatsThatLose) CheckDefaultModel(context.Context, int64, int64, chatprefs.Model) error {
	c.lose()
	return nil
}

func TestAMemberRemovedDuringTheCallChangesNothing(t *testing.T) {
	w := newWorld(t)
	windows := w.control()
	control := w.tools.appControl()
	control.Chats = chatsThatLose{w.chats(), func() { w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.one, w.bob) }}
	w.tools.SetAppControl(control)
	before := w.everyPreference()
	w.status(http.StatusNotFound, w.bobConv, "update_my_settings", map[string]any{"locale": "pt-BR", "chat_defaults": map[string]any{"model": backupModel}})
	if w.everyPreference() != before || len(windows.sent) != 0 {
		t.Fatalf("a person who left changed something or their windows were told %v", windows.sent)
	}
}
