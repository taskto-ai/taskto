package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/providers"
)

func prefsPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/chat-preferences", ws) }

func (c *client) setPrefs(ws int64, body map[string]any) ChatPreferences {
	c.e.t.Helper()
	return decode[ChatPreferences](c.e.t, c.expect(http.StatusOK, http.MethodPut, prefsPath(ws), body))
}

func (c *client) prefs(ws int64) ChatPreferences {
	c.e.t.Helper()
	return decode[ChatPreferences](c.e.t, c.expect(http.StatusOK, http.MethodGet, prefsPath(ws), nil))
}

func (e *env) effortModels() {
	e.runnable[1].Models[0].Effort = true
}

var (
	backupModel  = map[string]any{"provider": "backup", "model_id": "b-1"}
	backupRef    = agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}
	allDefaults  = map[string]any{"defaults": "all"}
	modelDefault = map[string]any{"defaults": "model"}
)

func TestPreferencesStartEmptyChangeInPartAndClear(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.effortModels()
	profile := e.agentProfile(ws, owner.id, "user")

	p := owner.prefs(ws)
	if p.AgentID != nil || p.Model != nil || p.Effort != nil || p.AgentActivity != "collapsed" || p.Permissions != "ask" || len(p.Effective.Notes) != 0 ||
		p.Effective.Model == nil || p.Effective.Model.Provider != defaultModel.Provider || p.Effective.Permissions != "ask" {
		t.Fatalf("with nothing saved: %+v", p)
	}
	owner.setPrefs(ws, map[string]any{"agent_id": profile, "model": backupModel})
	p = owner.setPrefs(ws, map[string]any{"effort": "high", "agent_activity": "hidden"})
	if p.AgentID == nil || *p.AgentID != profile || p.Model == nil || p.Model.Provider != "backup" || p.Effort == nil || *p.Effort != "high" || p.AgentActivity != "hidden" {
		t.Fatalf("a partial change lost something: %+v", p)
	}
	if f := p.Effective; f.AgentID == nil || *f.AgentID != profile || f.Model.Provider != "backup" || f.Effort == nil || *f.Effort != "high" || len(f.Notes) != 0 {
		t.Fatalf("effective %+v", f)
	}
	p = owner.setPrefs(ws, map[string]any{"agent_id": nil, "model": nil, "effort": nil, "agent_activity": nil, "cli_permissions": nil})
	if p.AgentID != nil || p.Model != nil || p.Effort != nil || p.AgentActivity != "collapsed" || p.Permissions != "ask" {
		t.Fatalf("after clearing: %+v", p)
	}
	for _, body := range []map[string]any{
		{}, {"effort": "extreme"}, {"effort": "default"}, {"agent_activity": "loud"}, {"cli_permissions": "everything"},
		{"model": map[string]any{"provider": "backup"}}, {"model": map[string]any{"provider": "backup", "model_id": "b-1", "account": "own-1"}}, {"other": 1},
	} {
		owner.expect(http.StatusBadRequest, http.MethodPut, prefsPath(ws), body)
	}
	owner.expectCode(http.StatusBadRequest, "model_unknown", http.MethodPut, prefsPath(ws), map[string]any{"model": map[string]any{"provider": "u999-x", "model_id": "m"}})
	owner.expectCode(http.StatusConflict, "model_unavailable", http.MethodPut, prefsPath(ws), map[string]any{"model": map[string]any{"provider": "backup", "model_id": "gone"}})
	owner.expectCode(http.StatusNotFound, "agent_profile_not_found", http.MethodPut, prefsPath(ws), map[string]any{"agent_id": 9999, "effort": "low"})
	if p := owner.prefs(ws); p.Effort != nil {
		t.Fatalf("a refused change was saved in part: %+v", p)
	}
}

func TestPreferencesBelongToOnePersonInOneWorkspace(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	other := e.workspace(owner)
	profile := e.agentProfile(ws, owner.id, "user")
	owner.setPrefs(ws, map[string]any{"agent_id": profile, "model": backupModel, "cli_permissions": "allow_all"})

	for who, p := range map[string]ChatPreferences{"another member": member.prefs(ws), "another workspace": owner.prefs(other)} {
		if p.AgentID != nil || p.Model != nil || p.Permissions != "ask" {
			t.Fatalf("%s reads %+v", who, p)
		}
	}
	member.expectCode(http.StatusNotFound, "agent_profile_not_found", http.MethodPut, prefsPath(ws), map[string]any{"agent_id": profile})
	owner.expectCode(http.StatusNotFound, "agent_profile_not_found", http.MethodPut, prefsPath(other), map[string]any{"agent_id": profile})
	member.expect(http.StatusNotFound, http.MethodGet, prefsPath(other), nil)
	member.expect(http.StatusNotFound, http.MethodPut, prefsPath(other), map[string]any{"effort": "low"})
	if c := member.create(ws, allDefaults); c.CLIPermissions != "ask" || c.Agent != nil {
		t.Fatalf("a member's chat took another person's defaults: %+v", c)
	}
	if c := owner.create(other, allDefaults); c.CLIPermissions != "ask" || c.Agent != nil {
		t.Fatalf("a chat took another workspace's defaults: %+v", c)
	}
}

func TestLeavingTheWorkspaceDropsThePreferences(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	member.setPrefs(ws, map[string]any{"effort": "high", "cli_permissions": "allow_all"})
	owner.expect(http.StatusNoContent, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", ws, member.id), nil)
	if n := e.count(`SELECT count(*) FROM chat_preferences WHERE user_id = ?`, member.id); n != 0 {
		t.Fatalf("%d rows outlived the membership", n)
	}
	e.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws, member.id)
	if p := member.prefs(ws); p.Effort != nil || p.Permissions != "ask" {
		t.Fatalf("a person who came back found %+v", p)
	}
}

func TestDefaultsApplyOnlyWhenTheRequestAsksForThem(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.effortModels()
	profile := e.agentProfile(ws, owner.id, "workspace")
	owner.setPrefs(ws, map[string]any{"agent_id": profile, "model": backupModel, "effort": "high", "cli_permissions": "allow_all"})
	explicit := map[string]any{"provider": defaultModel.Provider, "model_id": defaultModel.ModelID}

	for name, c := range map[string]struct {
		body   map[string]any
		agent  bool
		model  agentrt.ModelRef
		effort string
		perms  string
	}{
		"nothing asked":                 {map[string]any{}, false, defaultModel, "", "ask"},
		"all":                           {allDefaults, true, backupRef, "high", "allow_all"},
		"model and effort only":         {modelDefault, false, backupRef, "high", "ask"},
		"the standard assistant":        {map[string]any{"defaults": "all", "standard_agent": true}, false, backupRef, "high", "allow_all"},
		"a picked model with no effort": {map[string]any{"defaults": "all", "model": explicit}, true, defaultModel, "", "allow_all"},
		"a picked effort":               {map[string]any{"defaults": "all", "effort": "low"}, true, backupRef, "low", "allow_all"},
		"the model's own effort":        {map[string]any{"defaults": "all", "effort": "default"}, true, backupRef, "", "allow_all"},
		"asking picked":                 {map[string]any{"defaults": "all", "cli_permissions": "ask"}, true, backupRef, "high", "ask"},
	} {
		t.Run(name, func(t *testing.T) {
			got := owner.create(ws, c.body)
			effort := ""
			if got.Effort != nil {
				effort = *got.Effort
			}
			if (got.Agent != nil) != c.agent || e.modelOf(got) != c.model || effort != c.effort || got.CLIPermissions != c.perms || len(got.StartNotes) != 0 {
				t.Fatalf("started %+v on %+v", got, e.modelOf(got))
			}
		})
	}
	for _, body := range []map[string]any{
		{"defaults": "some"}, {"standard_agent": true, "agent_id": profile}, {"cli_permissions": "allow_all"}, {"defaults": "all", "cli_permissions": "allow_all"}, {"effort": "extreme"},
	} {
		owner.expect(http.StatusBadRequest, http.MethodPost, path(ws, ""), body)
	}
	owner.expectCode(http.StatusNotFound, "agent_profile_not_found", http.MethodPost, path(ws, ""), map[string]any{"defaults": "all", "agent_id": 9999})
	owner.expectCode(http.StatusBadRequest, "model_unknown", http.MethodPost, path(ws, ""), map[string]any{"defaults": "all", "model": map[string]any{"provider": "u999-x", "model_id": "m"}})
}

func TestAStaleDefaultFallsBackWithANoteThatStaysAndOnlyTheOwnerSees(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	viewer := e.invite(owner, ws, "viewer@example.com")
	profile := e.agentProfile(ws, owner.id, "workspace")
	owner.setPrefs(ws, map[string]any{"agent_id": profile, "model": backupModel})
	e.exec(`UPDATE agent_profiles SET enabled = 0 WHERE id = ?`, profile)
	e.runnable = e.runnable[:1]

	want := []string{"agent_unavailable", "model_unavailable"}
	eff := owner.prefs(ws).Effective
	if !slices.Equal(eff.Notes, want) || eff.AgentID != nil || eff.Model == nil || eff.Model.Provider != defaultModel.Provider {
		t.Fatalf("effective %+v", eff)
	}
	c := owner.create(ws, allDefaults)
	one := path(ws, fmt.Sprintf("/%d", c.ID))
	owner.expect(http.StatusOK, http.MethodPut, fmt.Sprintf("%s/members/%d", one, viewer.id), map[string]string{"role": RoleViewer})
	read := decode[ConversationDetail](t, owner.expect(http.StatusOK, http.MethodGet, one, nil))
	slices.Sort(read.StartNotes)
	if c.Agent != nil || e.modelOf(c) != defaultModel || !slices.Equal(read.StartNotes, want) {
		t.Fatalf("started %+v, read %+v", c, read)
	}
	if raw := viewer.expect(http.StatusOK, http.MethodGet, one, nil).Body.String(); strings.Contains(raw, "start_notes") {
		t.Fatalf("a reader saw the notes: %s", raw)
	}

	e.exec(`DELETE FROM agent_profiles WHERE id = ?`, profile)
	if p := owner.prefs(ws); p.AgentID != nil {
		t.Fatalf("a deleted profile is still the default: %+v", p)
	}
}

func TestADefaultModelThePolicyDeniesFallsBackOrFailsWithNoAlternative(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	owner.setPrefs(ws, map[string]any{"model": backupModel})
	e.allowOnly(ws, owner.id, "script/script-1")
	c := owner.create(ws, allDefaults)
	if e.modelOf(c) != defaultModel || !slices.Equal(c.StartNotes, []string{"model_denied"}) {
		t.Fatalf("started %+v on %+v", c, e.modelOf(c))
	}
	owner.expectCode(http.StatusForbidden, "agent_policy_model_denied", http.MethodPut, prefsPath(ws), map[string]any{"model": backupModel})

	e.allowOnly(ws, owner.id, "nobody/none")
	before := e.denials(owner.id, agentpolicy.ReasonModel)
	if eff := owner.prefs(ws).Effective; eff.Model != nil || !slices.Equal(eff.Notes, []string{"model_denied"}) {
		t.Fatalf("effective %+v", eff)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, before)
	owner.expectCode(http.StatusForbidden, "agent_policy_model_denied", http.MethodPost, path(ws, ""), allDefaults)
}

func TestAFailureToReadTheModelsIsAnErrorAndNeverAFallback(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	owner.setPrefs(ws, map[string]any{"model": backupModel})
	e.svc.SetContinueModels(func(context.Context, Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		return nil, errors.New("the catalog can't be read")
	})
	owner.expect(http.StatusInternalServerError, http.MethodPost, path(ws, ""), allDefaults)
	if n := e.count(`SELECT count(*) FROM conversations`); n != 0 {
		t.Fatalf("%d conversations were created", n)
	}
}

func TestModelsThatCannotBeReadHideNoSavedPreference(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	owner.setPrefs(ws, map[string]any{"model": backupModel, "effort": "high"})
	e.svc.SetContinueModels(func(context.Context, Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		return nil, errors.New("the catalog can't be read")
	})
	saved := owner.setPrefs(ws, map[string]any{"cli_permissions": "allow_all"})
	read := decode[ChatPreferences](t, owner.expect(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/chat-preferences", ws), nil))
	for _, p := range []ChatPreferences{saved, read} {
		if p.Permissions != "allow_all" || p.Effective.Permissions != "allow_all" || p.Model == nil || p.Effort == nil {
			t.Errorf("the saved fields are %+v", p)
		}
		if p.Effective.Model != nil || p.Effective.Effort != nil || !slices.Equal(p.Effective.Notes, []string{"model_unreadable"}) {
			t.Errorf("the effective defaults are %+v", p.Effective)
		}
	}
}

func TestACopyStartsOnTheDefaultModelAndNoOtherDefault(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	guest := e.invite(owner, ws, "guest@example.com")
	e.effortModels()
	source := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", source.ID))
	e.rt.rawEntries = map[int64][]json.RawMessage{source.agentIDForTest(t, e): {
		json.RawMessage(fmt.Sprintf(`{"id":1,"kind":"taskto.input","data":{"v":1,"author":%d},"model":[{"role":"user","content":"hello"}]}`, owner.id)),
	}}
	owner.expect(http.StatusOK, http.MethodPut, fmt.Sprintf("%s/members/%d", one, guest.id), map[string]string{"role": RoleViewer})
	profile := e.agentProfile(ws, owner.id, "workspace")
	guest.setPrefs(ws, map[string]any{"agent_id": profile, "model": backupModel, "effort": "high", "cli_permissions": "allow_all"})
	made := decode[Conversation](t, guest.expect(http.StatusCreated, http.MethodPost, one+"/copy", map[string]any{}))
	if e.modelOf(made) != backupRef || made.Agent != nil || made.Effort != nil || made.CLIPermissions != "ask" {
		t.Fatalf("copy %+v on %+v", made, e.modelOf(made))
	}
}

func TestOnlyABrowserSessionSetsTheDefaultPermission(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com")
	secret := decode[struct {
		Secret string `json:"token"`
	}](t, owner.expect(http.StatusCreated, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", ws), map[string]any{"name": "agent"})).Secret
	if secret == "" {
		t.Fatal("no token was made: the test proves nothing")
	}
	send := func(h http.Handler, method, body string, cookie bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, prefsPath(ws), strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if cookie {
			r.AddCookie(owner.cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	const allow = `{"cli_permissions":"allow_all"}`
	for _, cookie := range []bool{false, true} {
		for name, h := range map[string]http.Handler{"the route": e.h, "the route if it took tokens": auth.AcceptTokens(e.h)} {
			if rec := send(h, http.MethodPut, allow, cookie); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "token_refused") {
				t.Fatalf("%s, with a cookie %t: a token's save = %d %s", name, cookie, rec.Code, rec.Body)
			}
		}
	}
	nobody := &client{e: e}
	nobody.expect(http.StatusUnauthorized, http.MethodPut, prefsPath(ws), map[string]any{"cli_permissions": "allow_all"})
	owner.expect(http.StatusBadRequest, http.MethodPut, prefsPath(ws), map[string]any{"cli_permissions": "allow_all", "user_id": member.id})
	if n := e.count(`SELECT count(*) FROM chat_preferences`); n != 0 {
		t.Fatalf("a refused request saved %d rows", n)
	}
	if got := e.auditRows(audit.ChatDefaultPermissionChanged); len(got) != 0 {
		t.Fatalf("a refused request recorded %v", got)
	}
}

func TestOnlyThePreferencesRouteCanWriteTheDefaultPermission(t *testing.T) {
	var callers []string
	for _, dir := range []string{"internal", "cmd"} {
		tree := os.DirFS("../../" + dir)
		err := fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			raw, err := fs.ReadFile(tree, p)
			if err != nil {
				return err
			}
			text := string(raw)
			if strings.Contains(text, "chatprefs.SetPermission(") || strings.Contains(text, "INTO chat_preferences") || strings.Contains(text, "UPDATE chat_preferences") {
				callers = append(callers, dir+"/"+p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(callers)
	if want := []string{"internal/chatprefs/chatprefs.go", "internal/conversations/defaults.go"}; !slices.Equal(callers, want) {
		t.Fatalf("the default permission is written from %v, want only %v: an agent must never widen its own permission", callers, want)
	}
}

func TestDefaultsThatChangeWhatTheAgentDoesAreAudited(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.exec(`CREATE TRIGGER fail_event BEFORE INSERT ON audit_events WHEN NEW.action = 'chat_defaults_changed' BEGIN SELECT RAISE(ABORT, 'no event'); END`)
	owner.expect(http.StatusInternalServerError, http.MethodPut, prefsPath(ws), map[string]any{"effort": "high"})
	if p := owner.prefs(ws); p.Effort != nil {
		t.Fatalf("a failing event left %+v", p)
	}
	e.exec(`DROP TRIGGER fail_event`)
	owner.setPrefs(ws, map[string]any{"effort": "high"})
	owner.setPrefs(ws, map[string]any{"effort": "high", "agent_activity": "hidden"})
	want := []string{fmt.Sprintf(`actor=%d workspace=%d user=%d {"fields":["effort"]}`, owner.id, ws, owner.id)}
	if got := e.auditRows(audit.ChatDefaultsChanged); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestTheDefaultPermissionIsAuditedInItsOwnTransaction(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	allow, ask := map[string]any{"cli_permissions": "allow_all", "effort": "low"}, map[string]any{"cli_permissions": "ask"}
	owner.setPrefs(ws, ask)
	owner.setPrefs(ws, map[string]any{"effort": "high"})
	if got := e.auditRows(audit.ChatDefaultPermissionChanged); len(got) != 0 {
		t.Fatalf("no change recorded %v", got)
	}
	e.exec(`CREATE TRIGGER fail_event BEFORE INSERT ON audit_events
		WHEN NEW.action = 'chat_default_permission_changed' BEGIN SELECT RAISE(ABORT, 'no event'); END`)
	owner.expect(http.StatusInternalServerError, http.MethodPut, prefsPath(ws), allow)
	if p := owner.prefs(ws); p.Permissions != "ask" || *p.Effort != "high" {
		t.Fatalf("a failing event left %+v", p)
	}
	e.exec(`DROP TRIGGER fail_event`)
	owner.setPrefs(ws, allow)
	owner.setPrefs(ws, allow)
	owner.setPrefs(ws, map[string]any{"cli_permissions": nil})
	want := []string{
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"permissions":"allow_all"}`, owner.id, ws, owner.id),
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"permissions":"ask"}`, owner.id, ws, owner.id),
	}
	if got := e.auditRows(audit.ChatDefaultPermissionChanged); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestANeverPolicyWinsOverTheDefaultPermissionAtSaveAndAtCreation(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	policy := policytest.Recording(e.db)
	e.svc.SetPolicy(policy)
	owner.setPrefs(ws, map[string]any{"cli_permissions": "allow_all"})
	allowed := owner.create(ws, allDefaults)
	if allowed.CLIPermissions != "allow_all" {
		t.Fatalf("started with %q before the policy", allowed.CLIPermissions)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action = ? AND conversation_id = ?`, audit.ConversationPermissionsChanged, allowed.ID); n != 1 {
		t.Fatalf("%d events keep the chat that started allowing everything", n)
	}
	started := e.auditRows(audit.ConversationPermissionsChanged)
	if len(started) != 1 {
		t.Fatalf("a chat that starts allowing everything recorded %v", started)
	}
	policytest.Put(t, policy, ws, owner.id, nil, "never")

	p := owner.prefs(ws)
	if p.Permissions != "allow_all" || p.Effective.Permissions != "ask" || !slices.Equal(p.Effective.Notes, []string{"permission_denied"}) {
		t.Fatalf("under never: %+v", p)
	}
	if n := policytest.AllDenials(t, e.db); n != 0 {
		t.Fatalf("reading recorded %d denials", n)
	}
	c := owner.create(ws, allDefaults)
	if c.CLIPermissions != "ask" || !slices.Equal(c.StartNotes, []string{"permission_denied"}) {
		t.Fatalf("a chat started with %+v under never", c)
	}
	if got := e.auditRows(audit.ConversationPermissionsChanged); len(got) != 1 {
		t.Fatalf("a chat that asks recorded %v", got)
	}

	owner.setPrefs(ws, map[string]any{"cli_permissions": "ask"})
	before := len(e.auditRows(audit.ChatDefaultPermissionChanged))
	owner.expectCode(http.StatusForbidden, "agent_allow_all_denied", http.MethodPut, prefsPath(ws), map[string]any{"cli_permissions": "allow_all", "effort": "low"})
	if p := owner.prefs(ws); p.Permissions != "ask" || p.Effort != nil {
		t.Fatalf("a refused save left %+v", p)
	}
	if got := len(e.auditRows(audit.ChatDefaultPermissionChanged)); got != before {
		t.Fatalf("a refused save recorded %d events", got-before)
	}
	if n := policytest.Denials(t, e.db, owner.id, "allow_all_never"); n != 1 {
		t.Fatalf("a refused save recorded %d denials, want 1", n)
	}
}

type unreadableCeiling struct{ policytest.Allowing }

func (unreadableCeiling) Admit(_ context.Context, r agentpolicy.Request) (agentpolicy.Decision, error) {
	if r.Kind == agentpolicy.KindAllowAll {
		return agentpolicy.Decision{Allowed: true}, errors.New("the policy can't be read")
	}
	return agentpolicy.Decision{Allowed: true}, nil
}

func TestAPolicyThatCannotBeReadMeansAsking(t *testing.T) {
	for name, gate := range map[string]agentpolicy.Gate{"unreadable": unreadableCeiling{}, "none set": nil} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			owner.setPrefs(ws, map[string]any{"cli_permissions": "allow_all"})
			e.svc.SetPolicy(gate)
			if gate == nil {
				e.svc.SetContinueModels(nil)
			}
			c := owner.create(ws, allDefaults)
			if c.CLIPermissions != "ask" || !slices.Equal(c.StartNotes, []string{"permission_unreadable"}) {
				t.Fatalf("started %+v", c)
			}
			before := len(e.auditRows(audit.ChatDefaultPermissionChanged))
			e.exec(`UPDATE chat_preferences SET cli_permissions = 'ask'`)
			owner.expect(http.StatusInternalServerError, http.MethodPut, prefsPath(ws), map[string]any{"cli_permissions": "allow_all"})
			if p := owner.prefs(ws); p.Permissions != "ask" {
				t.Fatalf("saved %+v", p)
			}
			if got := len(e.auditRows(audit.ChatDefaultPermissionChanged)); got != before {
				t.Fatal("a failed save recorded an event")
			}
		})
	}
}

func TestStoredPreferencesAreReadByNoAutomaticStart(t *testing.T) {
	var readers []string
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "chatprefs.Load(") {
			readers = append(readers, f)
		}
	}
	if want := []string{"copy.go", "defaults.go"}; !slices.Equal(readers, want) {
		t.Fatalf("preferences are read in %v, want only %v", readers, want)
	}
}

func TestPreferencesOfAnAgentProfileInASpaceEndWithItsAccess(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	profile := e.agentProfile(ws, owner.id, "space")
	owner.setPrefs(ws, map[string]any{"agent_id": profile})
	e.exec(`DELETE FROM space_members WHERE user_id = ?`, owner.id)
	c := owner.create(ws, allDefaults)
	if c.Agent != nil || !slices.Equal(c.StartNotes, []string{"agent_unavailable"}) {
		t.Fatalf("started %+v", c)
	}
}
