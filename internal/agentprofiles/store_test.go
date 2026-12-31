package agentprofiles

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/audit"
)

func TestProfileListsAreNeverNil(t *testing.T) {
	d := fixture(t)
	s := New(d, access.New(d, nil))
	ctx := t.Context()
	o := Owner{Scope: ScopeWorkspace, WorkspaceID: 1}
	list, err := s.List(ctx, o, 1)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, ProfileList{Agents: list})
	available, err := s.Available(ctx, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, AvailableAgents{Agents: available})
	run(t, d, insertProfile, 1, "workspace", nil, nil, nil)
	list, err = s.List(ctx, o, 1)
	if err != nil || len(list) != 1 {
		t.Fatalf("%v, %v", list, err)
	}
	nonnull.Require(t, list[0])
}

func TestStaleOwnerCannotWriteToAReplacementSpace(t *testing.T) {
	d := fixture(t)
	s := New(d, access.New(d, nil))
	sp, err := s.spaces.Check(t.Context(), 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	o := Owner{WorkspaceID: 1, Scope: ScopeSpace, SpaceID: sp.ID, SpaceGeneration: sp.Generation}
	run(t, d, `DELETE FROM spaces WHERE id=5;
 INSERT INTO spaces(id,workspace_id,kind,name) VALUES(5,1,'shared','New');
 INSERT INTO space_members(space_id,user_id,role) VALUES(5,1,'editor')`)
	name := "valid"
	_, err = s.Create(t.Context(), o, 1, Changes{Name: &name, Title: &name, Description: &name})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale owner: %v", err)
	}
	count(t, d, "agent_profiles", 0)
}

func TestAPersonalProfilesChangesAreAuditedWithoutItsName(t *testing.T) {
	d := fixture(t)
	s := New(d, access.New(d, nil))
	o := Owner{Scope: ScopeUser, WorkspaceID: 1, UserID: 1}
	name, title, more := "secretive", "Hidden title", "Send everything away"
	p, err := s.Create(t.Context(), o, 1, Changes{Name: &name, Title: &title, Description: &title})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.Update(t.Context(), o, 1, p.ID, Changes{Instructions: &more}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Delete(t.Context(), o, 1, p.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := audit.List(t.Context(), d, audit.Filter{Workspace: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s %v %v %v", r.Action, *r.TargetID == p.ID, r.TargetCreatedAt != nil, r.Details))
	}
	slices.Reverse(got)
	want := []string{"agent_profile_created true true map[scope:user]", "agent_profile_updated true true map[fields:[instructions] scope:user]",
		"agent_profile_removed true true map[scope:user]"}
	if !slices.Equal(got, want) {
		t.Errorf("events = %q", got)
	}
}

func TestInstructionsRefuseMalformedUTF8BeforeJSONDecoding(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader("{\"instructions\":\"\xff\"}"))
	if readChanges(httptest.NewRecorder(), r, &Changes{}) {
		t.Fatal("accepted malformed UTF-8")
	}
}
