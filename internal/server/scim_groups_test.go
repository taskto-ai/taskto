package server

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

const groupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"

type groupStack struct {
	*scimStack
	token string
}

func newGroupStack(t *testing.T) *groupStack {
	t.Helper()
	s := newSCIMStack(t)
	return &groupStack{scimStack: s, token: s.issue(s.alice.cookie, s.one)}
}

func (g *groupStack) adoptMember(p person, subject string) {
	g.t.Helper()
	if code, body := g.adopt(g.alice.cookie, g.one, p.id, subject); code != http.StatusNoContent {
		g.t.Fatalf("adopt %d: %d %v", p.id, code, body)
	}
}

func (g *groupStack) newGroup(name string, members ...int64) int64 {
	g.t.Helper()
	values := []map[string]string{}
	for _, m := range members {
		values = append(values, map[string]string{"value": fmt.Sprint(m)})
	}
	rec := g.call(g.one, g.token, http.MethodPost, "Groups", map[string]any{"schemas": []string{groupSchema}, "displayName": name, "members": values})
	if rec.Code != http.StatusCreated || rec.Header().Get("Content-Type") != "application/scim+json" {
		g.t.Fatalf("create group %s: %d %s", name, rec.Code, rec.Body)
	}
	return idOf(decode(rec))
}

func (g *groupStack) patchMembers(group int64, op string, path string, members ...int64) *httpResult {
	g.t.Helper()
	values := []map[string]string{}
	for _, m := range members {
		values = append(values, map[string]string{"value": fmt.Sprint(m)})
	}
	rec := g.call(g.one, g.token, http.MethodPatch, fmt.Sprintf("Groups/%d", group), map[string]any{
		"schemas": []string{patchSchema}, "Operations": []map[string]any{{"op": op, "path": path, "value": values}}})
	return &httpResult{rec.Code, rec.Body.String()}
}

type httpResult struct {
	code int
	body string
}

func (g *groupStack) mapSpace(group, space int64, role string) {
	g.t.Helper()
	path := fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/spaces/%d", g.one, group, space)
	if code, body := g.browser(g.alice.cookie, http.MethodPut, path, map[string]any{"role": role}); code != http.StatusNoContent {
		g.t.Fatalf("map space: %d %v", code, body)
	}
}

func (g *groupStack) mapRole(group int64, role string) {
	g.t.Helper()
	path := fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/role", g.one, group)
	if code, body := g.browser(g.alice.cookie, http.MethodPut, path, map[string]any{"role": role}); code != http.StatusNoContent {
		g.t.Fatalf("map role: %d %v", code, body)
	}
}

func (g *groupStack) spaceRow(space, user int64) (role, source string, ok bool) {
	g.t.Helper()
	err := g.db.QueryRow(`SELECT role, source FROM space_members WHERE space_id = ? AND user_id = ?`, space, user).Scan(&role, &source)
	return role, source, err == nil
}

func (g *groupStack) role(user int64) string {
	g.t.Helper()
	var role string
	if err := g.db.QueryRow(`SELECT role FROM memberships WHERE workspace_id = ? AND user_id = ?`, g.one, user).Scan(&role); err != nil {
		g.t.Fatal(err)
	}
	return role
}

func (g *groupStack) reads(p person, space int64) bool {
	g.t.Helper()
	code, _ := g.browser(p.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d", g.one, space), nil)
	return code == http.StatusOK
}

func (g *groupStack) audited(action string) int64 {
	g.t.Helper()
	return g.count(`SELECT count(*) FROM audit_events WHERE action = ?`, action)
}

func TestAddingAndRemovingAGroupMemberGrantsAndWithdrawsSharedSpaceAccess(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Engineering")
	g.mapSpace(group, g.secret, "viewer")
	if g.reads(g.bob, g.secret) {
		t.Fatal("bob reads the space before he is in the group")
	}

	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("add: %d %s", res.code, res.body)
	}
	role, source, ok := g.spaceRow(g.secret, g.bob.id)
	if !ok || role != "viewer" || source != "scim" || !g.reads(g.bob, g.secret) {
		t.Fatalf("after the add: %q %q %v", role, source, ok)
	}
	if g.count(`SELECT count(*) FROM audit_events WHERE action = 'space_member_added' AND actor_kind = 'provisioning' AND actor_id IS NULL AND target_id = ?`, g.secret) != 1 {
		t.Fatal("the grant is not audited as the provisioning client")
	}
	if g.provisioned("scim_group_changed") != 1 || g.provisioned("scim_group_applied") != 1 {
		t.Fatal("the change and its effect are not both audited")
	}

	before := len(g.events())
	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusOK || len(g.events()) != before {
		t.Fatalf("a replayed add: %d, %d events more", res.code, len(g.events())-before)
	}

	if res := g.patchMembers(group, "remove", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("remove: %d %s", res.code, res.body)
	}
	if _, _, ok := g.spaceRow(g.secret, g.bob.id); ok || g.reads(g.bob, g.secret) {
		t.Fatal("bob keeps the space after leaving the group")
	}
	audittest.NoSecrets(t, g.db, map[string]string{"group name": "Engineering"})
}

func TestAGroupMappedToARoleMakesAndUnmakesAnAdmin(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Admins", g.bob.id)
	if g.role(g.bob.id) != "member" {
		t.Fatal("an unmapped group changed a role")
	}

	g.mapRole(group, "admin")
	if g.role(g.bob.id) != "admin" {
		t.Fatal("the mapping didn't promote the member")
	}
	if g.count(`SELECT count(*) FROM audit_events WHERE action = 'member_role_changed' AND actor_kind = 'user' AND actor_id = ? AND details LIKE '%"to":"admin"%'`, g.alice.id) != 1 {
		t.Fatal("the promotion by the admin's mapping is not audited as theirs")
	}

	path := fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/role", g.one, group)
	if code, body := g.browser(g.alice.cookie, http.MethodDelete, path, nil); code != http.StatusNoContent {
		t.Fatalf("unmap: %d %v", code, body)
	}
	if g.role(g.bob.id) != "member" {
		t.Fatal("removing the mapping left the group's admin")
	}
}

func TestARoleSetByHandOrGrantedByAnotherGroupStaysWhenAGroupIsLeft(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	first := g.newGroup("First", g.bob.id)
	second := g.newGroup("Second", g.bob.id)
	g.mapRole(first, "admin")
	g.mapRole(second, "admin")

	if res := g.patchMembers(first, "remove", "members", g.bob.id); res.code != http.StatusOK || g.role(g.bob.id) != "admin" {
		t.Fatalf("leaving one of two admin groups: %d, role %s", res.code, g.role(g.bob.id))
	}
	if res := g.patchMembers(second, "remove", "members", g.bob.id); res.code != http.StatusOK || g.role(g.bob.id) != "member" {
		t.Fatalf("leaving the last admin group: %d, role %s", res.code, g.role(g.bob.id))
	}

	g.patchMembers(first, "add", "members", g.bob.id)
	if g.role(g.bob.id) != "admin" {
		t.Fatal("not promoted again")
	}
	if code, body := g.browser(g.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/members/%d", g.one, g.bob.id), map[string]any{"role": "member"}); code != http.StatusNoContent {
		t.Fatalf("hand demotion: %d %v", code, body)
	}
	if code, body := g.browser(g.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/members/%d", g.one, g.bob.id), map[string]any{"role": "admin"}); code != http.StatusNoContent {
		t.Fatalf("hand promotion: %d %v", code, body)
	}
	g.patchMembers(first, "remove", "members", g.bob.id)
	if g.role(g.bob.id) != "admin" {
		t.Fatal("a role set by hand was withdrawn with the group")
	}
}

func TestAGroupWithNoMappingGrantsNothing(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	spaces := g.count(`SELECT count(*) FROM space_members`)
	group := g.newGroup("Unmapped", g.bob.id)
	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatal(res.body)
	}
	if g.role(g.bob.id) != "member" || g.count(`SELECT count(*) FROM space_members`) != spaces || g.reads(g.bob, g.secret) {
		t.Fatal("an unmapped group granted something")
	}
	if g.audited("scim_group_applied") != 0 || g.audited("member_role_changed") != 0 {
		t.Fatal("an unmapped group recorded an effect")
	}
}

func TestAManualMembershipIsNeverChangedOrRemovedByAGroup(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Team", g.bob.id)
	g.mapSpace(group, g.team, "viewer")

	if role, source, _ := g.spaceRow(g.team, g.bob.id); role != "editor" || source != "manual" {
		t.Fatalf("a manual row was changed by the mapping: %s %s", role, source)
	}
	var applied string
	if err := g.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'scim_group_applied'`).Scan(&applied); err != nil || applied != `{"added":0,"changed":0,"removed":0,"role_granted":0,"role_withdrawn":0,"skipped_manual":1}` {
		t.Fatalf("the skipped manual row: %v %s", err, applied)
	}
	g.patchMembers(group, "remove", "members", g.bob.id)
	if role, source, ok := g.spaceRow(g.team, g.bob.id); !ok || role != "editor" || source != "manual" {
		t.Fatalf("a manual row was removed by the group: %s %s %v", role, source, ok)
	}

	other := g.newGroup("Secret readers", g.bob.id)
	g.mapSpace(other, g.secret, "viewer")
	if _, source, _ := g.spaceRow(g.secret, g.bob.id); source != "scim" {
		t.Fatal("not granted")
	}
	path := fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", g.one, g.secret, g.bob.id)
	if code, body := g.browser(g.alice.cookie, http.MethodPatch, path, map[string]any{"role": "editor"}); code != http.StatusNoContent {
		t.Fatalf("hand change: %d %v", code, body)
	}
	if _, source, _ := g.spaceRow(g.secret, g.bob.id); source != "manual" {
		t.Fatal("a hand change left the row to the sync")
	}
	g.patchMembers(other, "remove", "members", g.bob.id)
	if role, _, ok := g.spaceRow(g.secret, g.bob.id); !ok || role != "editor" {
		t.Fatal("the group withdrew what an admin set")
	}
}

func TestTheLastAdminIsNeverDemotedByAGroup(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Admins", g.bob.id)
	g.mapRole(group, "admin")
	g.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, g.one, g.alice.id)
	g.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, g.one, g.carol.id)

	changed := g.audited("scim_group_changed")
	res := g.patchMembers(group, "remove", "members", g.bob.id)
	if res.code != http.StatusConflict {
		t.Fatalf("removing the last admin: %d %s", res.code, res.body)
	}
	if g.role(g.bob.id) != "admin" || g.count(`SELECT count(*) FROM scim_group_members WHERE group_id = ?`, group) != 1 || g.audited("scim_group_changed") != changed {
		t.Fatal("a refused removal changed something")
	}
	if g.provisioned("scim_sync_refused") != 1 {
		t.Fatal("the refusal is not recorded")
	}

	if rec := g.call(g.one, g.token, http.MethodDelete, fmt.Sprintf("Groups/%d", group), nil); rec.Code != http.StatusConflict || g.role(g.bob.id) != "admin" {
		t.Fatalf("deleting the last admin's group: %d", rec.Code)
	}
	refused, mapped := g.audited("scim_sync_refused"), g.audited("scim_group_mapped")
	path := fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/role", g.one, group)
	if code, _ := g.browser(g.bob.cookie, http.MethodDelete, path, nil); code != http.StatusConflict || g.role(g.bob.id) != "admin" {
		t.Fatalf("unmapping the last admin's role: %d", code)
	}
	if g.audited("scim_sync_refused") != refused || g.audited("scim_group_mapped") != mapped {
		t.Fatal("an admin's refused mapping change was recorded")
	}
}

func TestAGroupOfAnotherWorkspaceIsNeverReachedOrMapped(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	otherToken := g.issue(g.alice.cookie, g.two)
	foreign := idOf(decode(g.call(g.two, otherToken, http.MethodPost, "Groups", map[string]any{"schemas": []string{groupSchema}, "displayName": "Foreign"})))
	if foreign == 0 {
		t.Fatal("no group in the other workspace")
	}
	local := g.newGroup("Local")

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := g.call(g.one, g.token, method, fmt.Sprintf("Groups/%d", foreign), map[string]any{
			"displayName": "x", "Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "x"}}})
		if rec.Code != http.StatusNotFound || g.detail(rec) != "scim_group_not_found" {
			t.Errorf("%s of another workspace's group: %d %s", method, rec.Code, rec.Body)
		}
	}
	if g.count(`SELECT count(*) FROM scim_groups WHERE id = ? AND display_name = 'Foreign'`, foreign) != 1 {
		t.Fatal("another workspace's group changed")
	}

	if code, body := g.browser(g.alice.cookie, http.MethodPut, fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/role", g.one, foreign), map[string]any{"role": "admin"}); code != http.StatusNotFound || body["code"] != "scim_group_not_found" {
		t.Errorf("mapping another workspace's group: %d %v", code, body)
	}
	if code, body := g.browser(g.alice.cookie, http.MethodPut, fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/spaces/%d", g.one, local, g.alicePrivate2), map[string]any{"role": "viewer"}); code != http.StatusNotFound || body["code"] != "space_not_found" {
		t.Errorf("mapping another workspace's space: %d %v", code, body)
	}
	if code, body := g.browser(g.alice.cookie, http.MethodPut, fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/spaces/%d", g.one, local, g.alice.private), map[string]any{"role": "viewer"}); code != http.StatusNotFound {
		t.Errorf("mapping a private space: %d %v", code, body)
	}
	if code, _ := g.browser(g.bob.cookie, http.MethodPut, fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/role", g.one, local), map[string]any{"role": "admin"}); code != http.StatusForbidden {
		t.Errorf("a member mapping a group: %d", code)
	}

	otherUser := idOf(g.create(g.two, otherToken, "other@example.test", "sub-other"))
	before := len(g.events())
	if res := g.patchMembers(local, "add", "members", otherUser); res.code != http.StatusBadRequest {
		t.Errorf("adding another workspace's person: %d %s", res.code, res.body)
	}
	if res := g.patchMembers(local, "add", "members", g.carol.id); res.code != http.StatusBadRequest {
		t.Errorf("adding a person the directory doesn't manage: %d %s", res.code, res.body)
	}
	if len(g.events()) != before {
		t.Fatal("a refused request recorded an event")
	}
}

func TestTwoGroupsGrantingTheSameSpaceKeepTheWiderRoleUntilBothAreLeft(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	readers := g.newGroup("Readers", g.bob.id)
	writers := g.newGroup("Writers", g.bob.id)
	g.mapSpace(readers, g.secret, "viewer")
	if role, _, _ := g.spaceRow(g.secret, g.bob.id); role != "viewer" {
		t.Fatalf("first grant: %s", role)
	}
	g.mapSpace(writers, g.secret, "editor")
	if role, _, _ := g.spaceRow(g.secret, g.bob.id); role != "editor" {
		t.Fatalf("both groups: %s", role)
	}
	g.patchMembers(writers, "remove", "members", g.bob.id)
	if role, _, ok := g.spaceRow(g.secret, g.bob.id); !ok || role != "viewer" {
		t.Fatalf("after leaving the wider group: %s %v", role, ok)
	}
	if rec := g.call(g.one, g.token, http.MethodDelete, fmt.Sprintf("Groups/%d", readers), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if _, _, ok := g.spaceRow(g.secret, g.bob.id); ok || g.reads(g.bob, g.secret) {
		t.Fatal("a deleted group left its grant")
	}
	if g.count(`SELECT count(*) FROM space_members WHERE space_id = ? AND user_id = ?`, g.secret, g.carol.id) != 1 {
		t.Fatal("someone else's membership changed")
	}
}

func TestAnArchivedSpaceIsIgnoredAndAMappingNeedsASharedSpace(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Readers", g.bob.id)
	g.mapSpace(group, g.secret, "viewer")
	if code, body := g.browser(g.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/spaces/%d", g.one, g.secret), map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("archive: %d %v", code, body)
	}
	g.patchMembers(group, "remove", "members", g.bob.id)
	if _, _, ok := g.spaceRow(g.secret, g.bob.id); !ok {
		t.Fatal("a sync touched an archived space")
	}
	if code, body := g.browser(g.alice.cookie, http.MethodPut, fmt.Sprintf("/api/workspaces/%d/scim/mappings/%d/spaces/%d", g.one, group, g.secret), map[string]any{"role": "viewer"}); code != http.StatusNotFound {
		t.Fatalf("mapping an archived space: %d %v", code, body)
	}
}

func TestGroupsReplaceListAndDeleteInTheShapeProvidersRead(t *testing.T) {
	g := newGroupStack(t)
	bob := idOf(g.create(g.one, g.token, "bob2@example.test", "sub-bob2"))
	group := g.newGroup("Sales", bob)

	rec := g.call(g.one, g.token, http.MethodGet, fmt.Sprintf("Groups/%d", group), nil)
	subset(t, "group", map[string]any{
		"schemas": []any{groupSchema}, "id": fmt.Sprint(group), "displayName": "Sales",
		"members": []any{map[string]any{"value": fmt.Sprint(bob), "type": "User", "$ref": fmt.Sprintf("/scim/v2/workspaces/%d/Users/%d", g.one, bob)}},
		"meta":    map[string]any{"resourceType": "Group", "location": fmt.Sprintf("/scim/v2/workspaces/%d/Groups/%d", g.one, group)},
	}, decode(rec))

	rec = g.call(g.one, g.token, http.MethodGet, `Groups?filter=displayName%20eq%20%22Sales%22&excludedAttributes=members`, nil)
	list := decode(rec)
	if list["totalResults"] != float64(1) {
		t.Fatalf("filtered list: %s", rec.Body)
	}
	if _, has := list["Resources"].([]any)[0].(map[string]any)["members"]; has {
		t.Fatal("excludedAttributes=members still returned the members")
	}
	if rec := g.call(g.one, g.token, http.MethodGet, `Groups?filter=members%20eq%20%22x%22`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unserved filter: %d", rec.Code)
	}

	if rec := g.call(g.one, g.token, http.MethodPost, "Groups", map[string]any{"displayName": "Sales"}); rec.Code != http.StatusConflict || g.detail(rec) != "scim_group_exists" {
		t.Fatalf("a duplicate name: %d %s", rec.Code, rec.Body)
	}
	rec = g.call(g.one, g.token, http.MethodPut, fmt.Sprintf("Groups/%d", group), map[string]any{"schemas": []string{groupSchema}, "displayName": "Sales EMEA", "members": []any{}})
	if rec.Code != http.StatusOK || decode(rec)["displayName"] != "Sales EMEA" || len(decode(rec)["members"].([]any)) != 0 {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	if rec := g.call(g.one, g.token, http.MethodDelete, fmt.Sprintf("Groups/%d", group), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := g.call(g.one, g.token, http.MethodGet, fmt.Sprintf("Groups/%d", group), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d", rec.Code)
	}
	for _, tail := range []string{"ResourceTypes", "Schemas"} {
		if rec := g.call(g.one, g.token, http.MethodGet, tail, nil); decode(rec)["totalResults"] != float64(2) {
			t.Errorf("%s: %s", tail, rec.Body)
		}
	}
}

func TestADeletedPersonLeavesTheirGroupsAndTheMappingsStayAdminOnly(t *testing.T) {
	g := newGroupStack(t)
	person := idOf(g.create(g.one, g.token, "gone@example.test", "sub-gone"))
	group := g.newGroup("Crew", person)
	if rec := g.call(g.one, g.token, http.MethodDelete, fmt.Sprintf("Users/%d", person), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete user: %d", rec.Code)
	}
	if g.count(`SELECT count(*) FROM scim_group_members WHERE group_id = ?`, group) != 0 {
		t.Fatal("a deleted person is still in the group")
	}
	path := fmt.Sprintf("/api/workspaces/%d/scim/mappings", g.one)
	if code, _ := g.browser(g.bob.cookie, http.MethodGet, path, nil); code != http.StatusForbidden {
		t.Fatalf("a member reading the mappings: %d", code)
	}
	if rec := g.request(http.MethodGet, path, nil, bearer(g.token)); rec.Code == http.StatusOK {
		t.Fatal("the SCIM token opened an admin route")
	}
	code, body := g.browser(g.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || len(body["groups"].([]any)) != 1 {
		t.Fatalf("mappings: %d %v", code, body)
	}
}

func TestADeactivatedGroupMemberStaysInTheirGroupsAndGetsTheGrantsBackWhenActivated(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Crew", g.bob.id)
	if rec := g.patchActive(g.one, g.token, g.bob.id, false); rec.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", rec.Code, rec.Body)
	}
	if g.count(`SELECT count(*) FROM scim_group_members WHERE group_id = ?`, group) != 1 {
		t.Fatal("deactivating took the person out of their group")
	}

	g.mapSpace(group, g.secret, "viewer")
	g.mapRole(group, "admin")
	if res := g.patchMembers(group, "remove", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("removing a deactivated member: %d %s", res.code, res.body)
	}
	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("adding a deactivated member: %d %s", res.code, res.body)
	}
	if g.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, g.one, g.bob.id) != 0 {
		t.Fatal("a group change gave a deactivated person a membership")
	}

	if rec := g.patchActive(g.one, g.token, g.bob.id, true); rec.Code != http.StatusOK {
		t.Fatalf("activate: %d %s", rec.Code, rec.Body)
	}
	if g.role(g.bob.id) != "admin" {
		t.Fatalf("the group's role did not come back: %s", g.role(g.bob.id))
	}
	if _, source, ok := g.spaceRow(g.secret, g.bob.id); !ok || source != "scim" {
		t.Fatal("the group's space did not come back")
	}
}

func TestAHandDemotionOfAGroupAdminIsNotUndoneByTheGroup(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Admins", g.bob.id)
	g.mapRole(group, "admin")
	if g.role(g.bob.id) != "admin" {
		t.Fatal("not promoted")
	}
	path := fmt.Sprintf("/api/workspaces/%d/members/%d", g.one, g.bob.id)
	if code, body := g.browser(g.alice.cookie, http.MethodPatch, path, map[string]any{"role": "member"}); code != http.StatusNoContent {
		t.Fatalf("hand demotion: %d %v", code, body)
	}

	g.mapRole(group, "member")
	g.mapRole(group, "admin")
	g.patchMembers(group, "remove", "members", g.bob.id)
	g.patchMembers(group, "add", "members", g.bob.id)
	if g.role(g.bob.id) != "member" {
		t.Fatalf("the group overwrote the hand demotion: %s", g.role(g.bob.id))
	}
	if source, ok := g.member(g.one, g.bob.id); !ok || source != "scim" {
		t.Fatalf("the membership left the directory: %s %v", source, ok)
	}
	if rec := g.call(g.one, g.token, http.MethodGet, fmt.Sprintf("Users/%d", g.bob.id), nil); rec.Code != http.StatusOK {
		t.Fatalf("the directory no longer sees the person: %d", rec.Code)
	}
}

func TestAGroupsExternalIDChangeIsAuditedAndAnUnchangedOneIsNot(t *testing.T) {
	g := newGroupStack(t)
	group := g.newGroup("Crew")
	put := func(external string) int {
		return g.call(g.one, g.token, http.MethodPut, fmt.Sprintf("Groups/%d", group), map[string]any{
			"schemas": []string{groupSchema}, "displayName": "Crew", "externalId": external}).Code
	}
	if put("ext-1") != http.StatusOK {
		t.Fatal("first externalId")
	}
	changed := g.audited("scim_group_changed")
	if changed != 1 {
		t.Fatalf("an externalId change recorded %d events", changed)
	}
	var details string
	if err := g.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'scim_group_changed'`).Scan(&details); err != nil || details != `{"fields":["externalId"],"members_added":0,"members_removed":0}` {
		t.Fatalf("details: %v %s", err, details)
	}
	if put("ext-1") != http.StatusOK || g.audited("scim_group_changed") != changed {
		t.Fatal("an unchanged externalId was recorded")
	}
}

func TestAPersonWhoLeftIsIgnoredInAGroupReplaceAndANeverKnownIdIsRefused(t *testing.T) {
	g := newGroupStack(t)
	gone := idOf(g.create(g.one, g.token, "gone@example.test", "sub-gone"))
	kept := idOf(g.create(g.one, g.token, "kept@example.test", "sub-kept"))
	group := g.newGroup("Crew", kept)
	if rec := g.call(g.one, g.token, http.MethodDelete, fmt.Sprintf("Users/%d", gone), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete user: %d", rec.Code)
	}

	members := func(ids ...int64) int {
		values := []map[string]string{}
		for _, id := range ids {
			values = append(values, map[string]string{"value": fmt.Sprint(id)})
		}
		return g.call(g.one, g.token, http.MethodPut, fmt.Sprintf("Groups/%d", group), map[string]any{
			"schemas": []string{groupSchema}, "displayName": "Crew", "members": values}).Code
	}
	if code := members(kept, gone); code != http.StatusOK {
		t.Fatalf("replace with a deleted person: %d", code)
	}
	if res := g.patchMembers(group, "add", "members", gone); res.code != http.StatusOK {
		t.Fatalf("patch with a deleted person: %d %s", res.code, res.body)
	}
	if g.count(`SELECT count(*) FROM scim_group_members WHERE group_id = ?`, group) != 1 {
		t.Fatal("a deleted person was added to the group")
	}

	var high int64
	if err := g.db.QueryRow(`SELECT high FROM user_ids WHERE id = 1`).Scan(&high); err != nil {
		t.Fatal(err)
	}
	purged := high + 7
	g.exec(`UPDATE user_ids SET high = ? WHERE id = 1`, purged+1)
	if code := members(kept, purged); code != http.StatusOK {
		t.Fatalf("replace with a purged account: %d", code)
	}
	if code := members(kept, 999999); code != http.StatusBadRequest {
		t.Fatalf("replace with an id nobody had: %d", code)
	}
	if res := g.patchMembers(group, "add", "members", 999999); res.code != http.StatusBadRequest {
		t.Fatalf("patch with an id nobody had: %d", res.code)
	}
}

func (g *groupStack) pulledByDirectory(p person) {
	g.t.Helper()
	g.exec(`UPDATE scim_users SET source = 'directory' WHERE workspace_id = ? AND user_id = ?`, g.one, p.id)
}

func TestAPersonTheDirectoryPullManagesCannotBeAddedToAGroup(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	g.pulledByDirectory(g.bob)
	kept := idOf(g.create(g.one, g.token, "kept@example.test", "sub-kept"))
	group := g.newGroup("Crew", kept)

	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusBadRequest {
		t.Fatalf("patch add: %d %s", res.code, res.body)
	}
	replace := g.call(g.one, g.token, http.MethodPut, fmt.Sprintf("Groups/%d", group), map[string]any{
		"schemas": []string{groupSchema}, "displayName": "Crew", "members": []map[string]string{{"value": fmt.Sprint(g.bob.id)}}})
	if replace.Code != http.StatusBadRequest {
		t.Fatalf("replace: %d %s", replace.Code, replace.Body)
	}
	created := g.call(g.one, g.token, http.MethodPost, "Groups", map[string]any{
		"schemas": []string{groupSchema}, "displayName": "Other", "members": []map[string]string{{"value": fmt.Sprint(g.bob.id)}}})
	if created.Code != http.StatusBadRequest {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	if g.count(`SELECT count(*) FROM scim_group_members WHERE user_id = ?`, g.bob.id) != 0 {
		t.Fatal("a person the pull manages is in a group")
	}
	if res := g.patchMembers(group, "remove", "members", g.bob.id); res.code != http.StatusOK {
		t.Fatalf("removing a person who is not a member: %d %s", res.code, res.body)
	}
	fresh := idOf(g.create(g.one, g.token, "fresh@example.test", "sub-fresh"))
	if res := g.patchMembers(group, "add", "members", fresh); res.code != http.StatusOK {
		t.Fatalf("a person SCIM manages: %d %s", res.code, res.body)
	}
}

func TestADeletedPersonOfTheDirectoryPullIsRefusedLikeAnUnknownId(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	g.pulledByDirectory(g.bob)
	g.exec(`UPDATE scim_users SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE workspace_id = ? AND user_id = ?`, g.one, g.bob.id)
	group := g.newGroup("Crew")
	if res := g.patchMembers(group, "add", "members", g.bob.id); res.code != http.StatusBadRequest {
		t.Fatalf("add a deleted person of the pull: %d %s", res.code, res.body)
	}
}

func TestAMappingNeverChangesAPersonTheDirectoryPullManages(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Engineering", g.bob.id)
	g.pulledByDirectory(g.bob)

	g.mapSpace(group, g.secret, "viewer")
	if _, _, ok := g.spaceRow(g.secret, g.bob.id); ok || g.reads(g.bob, g.secret) {
		t.Fatal("a space mapping reached a person the pull manages")
	}
	g.mapRole(group, "admin")
	if g.role(g.bob.id) != "member" {
		t.Fatal("a role mapping reached a person the pull manages")
	}
	if g.count(`SELECT count(*) FROM scim_role_grants WHERE user_id = ?`, g.bob.id) != 0 {
		t.Fatal("a role grant was recorded for a person the pull manages")
	}
}

func TestAMappingStillChangesAPersonSCIMManages(t *testing.T) {
	g := newGroupStack(t)
	g.adoptMember(g.bob, "sub-bob")
	group := g.newGroup("Engineering", g.bob.id)
	g.mapSpace(group, g.secret, "viewer")
	g.mapRole(group, "admin")
	if _, source, ok := g.spaceRow(g.secret, g.bob.id); !ok || source != "scim" || g.role(g.bob.id) != "admin" {
		t.Fatal("a mapping did not reach a person SCIM manages")
	}
}
