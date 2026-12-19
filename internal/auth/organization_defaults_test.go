package auth

import (
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

func (o *orgEnv) setOrganizationCreation(mode string) {
	o.t.Helper()
	o.exec(o.t, `INSERT INTO organization_defaults (organization_id, workspace_creation, updated_at) VALUES (1, ?, ?)
		ON CONFLICT (organization_id) DO UPDATE SET workspace_creation = excluded.workspace_creation`, mode, stampForTests)
}

func ptr[T any](v T) *T { return &v }

func TestTheStricterCreationModeOfTheServerAndTheOrganizationDecidesForItsMembers(t *testing.T) {
	modes := []string{CreateByAnyone, CreateByAdmins, CreateByNobody}
	type outcome struct{ orgMember, orgAdmin, outsider, outsiderAdmin bool }
	want := map[[2]string]outcome{
		{CreateByAnyone, CreateByAnyone}: {true, true, true, true},
		{CreateByAnyone, CreateByAdmins}: {false, true, true, true},
		{CreateByAnyone, CreateByNobody}: {false, false, true, true},
		{CreateByAdmins, CreateByAnyone}: {false, true, false, true},
		{CreateByAdmins, CreateByAdmins}: {false, true, false, true},
		{CreateByAdmins, CreateByNobody}: {false, false, false, true},
		{CreateByNobody, CreateByAnyone}: {false, false, false, false},
		{CreateByNobody, CreateByAdmins}: {false, false, false, false},
		{CreateByNobody, CreateByNobody}: {false, false, false, false},
	}
	for _, server := range modes {
		for _, org := range modes {
			t.Run("server "+server+", organization "+org, func(t *testing.T) {
				o := newOrgEnv(t)
				orgMember, _ := o.join(o.invite(o.owner, o.acme, "member@example.com", RoleMember), "Member")
				outsider, _ := o.join(o.invite(o.owner, o.setup, "outsider@example.com", RoleMember), "Outsider")
				outsiderAdmin, _ := o.join(o.invite(o.owner, o.setup, "outsideradmin@example.com", RoleAdmin), "Outsider admin")
				o.setOrganizationCreation(org)
				o.svc.SetWorkspaceCreation(server)
				w := want[[2]string{server, org}]
				for who, c := range map[string]struct {
					client *client
					want   bool
				}{
					"an org workspace's member":    {orgMember, w.orgMember},
					"an org workspace's admin":     {o.owner, w.orgAdmin},
					"an outsider":                  {outsider, w.outsider},
					"an outsider that is an admin": {outsiderAdmin, w.outsiderAdmin},
				} {
					if got := decode[me](t, c.client.do(http.MethodGet, "/api/me", nil)).CanCreateWorkspace; got != c.want {
						t.Errorf("%s: can_create_workspace = %v, want %v", who, got, c.want)
					}
					before := o.count(`SELECT count(*) FROM workspaces`)
					rec := c.client.do(http.MethodPost, "/api/workspaces", map[string]string{"name": "W"})
					if c.want {
						expect(t, rec, http.StatusCreated)
						continue
					}
					expect(t, rec, http.StatusForbidden)
					if code := decode[struct{ Code string }](t, rec).Code; code != string(apierr.CodeWorkspaceCreation) {
						t.Errorf("%s: code %q", who, code)
					}
					if n := o.count(`SELECT count(*) FROM workspaces`); n != before {
						t.Errorf("%s: a refused call made a workspace", who)
					}
				}
			})
		}
	}
}

func TestAnOrganizationCreationModeAppliesAtTheNextCreationWithoutARestart(t *testing.T) {
	o := newOrgEnv(t)
	o.svc.SetWorkspaceCreation(CreateByAnyone)
	member, _ := o.join(o.invite(o.owner, o.acme, "member@example.com", RoleMember), "Member")
	expect(t, member.do(http.MethodPost, "/api/workspaces", map[string]string{"name": "Before"}), http.StatusCreated)
	o.setOrganizationCreation(CreateByNobody)
	expect(t, member.do(http.MethodPost, "/api/workspaces", map[string]string{"name": "After"}), http.StatusForbidden)
	o.exec(o.t, `DELETE FROM organization_workspaces`)
	expect(t, member.do(http.MethodPost, "/api/workspaces", map[string]string{"name": "Left"}), http.StatusCreated)
}

func TestTheOperatorChangesTheDefaultsAndEachChangeIsAuditedOnce(t *testing.T) {
	o := newOrgEnv(t)
	state, err := o.svc.organizationState(o.operator)
	if err != nil {
		t.Fatal(err)
	}
	if state.Defaults == nil || *state.Defaults != (OrganizationDefaults{WorkspaceCreation: CreateByAnyone}) {
		t.Fatalf("a new organization's defaults are %+v", state.Defaults)
	}

	change := OrganizationDefaultsChange{StorageQuotaWorkspace: ptr(int64(1 << 30)), StorageQuotaUser: ptr(int64(1 << 20)), WorkspaceCreation: ptr(CreateByAdmins)}
	if err := o.svc.changeOrganizationDefaults(o.operator, change); err != nil {
		t.Fatal(err)
	}
	ev := o.one(audit.OrganizationDefaultsChanged)
	wantID(t, "workspace", ev.WorkspaceID, o.setup)
	wantID(t, "actor", ev.ActorID, o.ownerID)
	wantID(t, "target", ev.TargetID, 1)
	if ev.TargetType != audit.TargetOrganization {
		t.Errorf("target type %q", ev.TargetType)
	}
	if got := ev.Details["workspace_creation"]; got != CreateByAdmins {
		t.Errorf("details = %v", ev.Details)
	}
	if got := ev.Details["storage_quota_workspace"]; got != float64(1<<30) {
		t.Errorf("details = %v", ev.Details)
	}
	if fields, _ := ev.Details["fields"].([]any); len(fields) != 3 {
		t.Errorf("fields = %v", ev.Details["fields"])
	}
	state, err = o.svc.organizationState(o.operator)
	if err != nil {
		t.Fatal(err)
	}
	if *state.Defaults != (OrganizationDefaults{StorageQuotaWorkspace: 1 << 30, StorageQuotaUser: 1 << 20, WorkspaceCreation: CreateByAdmins}) {
		t.Errorf("defaults %+v", state.Defaults)
	}

	if err := o.svc.changeOrganizationDefaults(o.operator, change); err != nil {
		t.Fatal(err)
	}
	if err := o.svc.changeOrganizationDefaults(o.operator, OrganizationDefaultsChange{StorageQuotaUser: ptr(int64(1 << 20))}); err != nil {
		t.Fatal(err)
	}
	if n := len(o.events(audit.OrganizationDefaultsChanged)); n != 1 {
		t.Errorf("saving what is already there recorded %d events in all, want 1", n)
	}

	if err := o.svc.changeOrganizationDefaults(o.operator, OrganizationDefaultsChange{StorageQuotaWorkspace: ptr(int64(0))}); err != nil {
		t.Fatal(err)
	}
	second := o.events(audit.OrganizationDefaultsChanged)
	if len(second) != 2 {
		t.Fatalf("%d events, want 2", len(second))
	}
	last := second[1]
	if fields, _ := last.Details["fields"].([]any); len(fields) != 1 || fields[0] != "storage_quota_workspace" {
		t.Errorf("fields = %v", last.Details["fields"])
	}
	if _, ok := last.Details["storage_quota_user"]; ok {
		t.Errorf("an unchanged field was recorded: %v", last.Details)
	}
	if n := o.count(`SELECT storage_quota_user FROM organization_defaults`); n != 1<<20 {
		t.Errorf("a partial change reset another field: %d", n)
	}
}

func TestOnlyTheOperatorChangesTheDefaultsAndARefusalRecordsNothing(t *testing.T) {
	o := newOrgEnv(t)
	change := OrganizationDefaultsChange{StorageQuotaWorkspace: ptr(int64(5)), WorkspaceCreation: ptr(CreateByNobody)}
	if err := o.svc.changeOrganizationDefaults(o.acting, change); !errors.Is(err, errNotOperator) {
		t.Errorf("an org admin: %v, want errNotOperator", err)
	}
	if n := o.count(`SELECT count(*) FROM audit_events WHERE action = 'organization_defaults_changed'`); n != 0 {
		t.Errorf("a refused change recorded %d events", n)
	}
	if n := o.count(`SELECT count(*) FROM organization_defaults`); n != 0 {
		t.Errorf("a refused change wrote %d rows", n)
	}

	o.exec(o.t, `DELETE FROM organizations`)
	if err := o.svc.changeOrganizationDefaults(o.operator, change); !errors.Is(err, errNoOrganization) {
		t.Errorf("no organization: %v, want errNoOrganization", err)
	}
	if n := o.count(`SELECT count(*) FROM audit_events WHERE action = 'organization_defaults_changed'`); n != 0 {
		t.Errorf("a change with no organization recorded %d events", n)
	}
}

func TestADefaultsChangeThatFailsToAuditLeavesTheDefaultsAlone(t *testing.T) {
	o := newOrgEnv(t)
	o.exec(o.t, `CREATE TRIGGER refuse_defaults_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'organization_defaults_changed' BEGIN SELECT RAISE(ABORT, 'no audit'); END`)
	if err := o.svc.changeOrganizationDefaults(o.operator, OrganizationDefaultsChange{StorageQuotaUser: ptr(int64(9))}); err == nil {
		t.Fatal("the change was saved although its audit event failed")
	}
	if n := o.count(`SELECT count(*) FROM organization_defaults`); n != 0 {
		t.Errorf("the defaults were written outside the audit transaction: %d rows", n)
	}
}

func TestTheDefaultsAreChecked(t *testing.T) {
	for name, tt := range map[string]struct {
		change OrganizationDefaultsChange
		field  string
	}{
		"nothing to change":           {OrganizationDefaultsChange{}, ""},
		"a negative workspace quota":  {OrganizationDefaultsChange{StorageQuotaWorkspace: ptr(int64(-1))}, "storage_quota_workspace"},
		"a negative member quota":     {OrganizationDefaultsChange{StorageQuotaUser: ptr(int64(-1))}, "storage_quota_user"},
		"a quota past the safe range": {OrganizationDefaultsChange{StorageQuotaUser: ptr(int64(maxOrganizationQuota + 1))}, "storage_quota_user"},
		"an unknown mode":             {OrganizationDefaultsChange{WorkspaceCreation: ptr("everyone")}, "workspace_creation"},
		"an empty mode":               {OrganizationDefaultsChange{WorkspaceCreation: ptr("")}, "workspace_creation"},
	} {
		t.Run(name, func(t *testing.T) {
			if tt.change.empty() != (name == "nothing to change") {
				t.Errorf("empty() = %v", tt.change.empty())
			}
			if got := tt.change.invalidField(); got != tt.field {
				t.Errorf("invalidField() = %q, want %q", got, tt.field)
			}
		})
	}
	ok := OrganizationDefaultsChange{StorageQuotaWorkspace: ptr(int64(maxOrganizationQuota)), WorkspaceCreation: ptr(CreateByNobody)}
	if ok.empty() || ok.invalidField() != "" {
		t.Errorf("a valid change is refused: %+v", ok)
	}
}
