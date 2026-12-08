package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
)

func (s *stack) marks(space int64) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/agent-private", s.one, space)
}

func (s *stack) markPaths(cookie string, space int64) []string {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodGet, s.marks(space), nil)
	if code != http.StatusOK {
		s.t.Fatalf("list marks of %d = %d %v", space, code, body)
	}
	out := []string{}
	for _, v := range body["paths"].([]any) {
		out = append(out, v.(map[string]any)["path"].(string))
	}
	return out
}

func (s *stack) mark(cookie string, space int64, path string, folder bool) (int, map[string]any) {
	return s.browser(cookie, http.MethodPost, s.marks(space), map[string]any{"path": path, "folder": folder})
}

func (s *stack) markRows(space int64) int64 {
	return s.scalar(`SELECT count(*) FROM agent_private_paths WHERE space_id = ?`, space)
}

func TestAnyMemberMarksAPathPrivateInASharedSpaceAndItIsAudited(t *testing.T) {
	s := newStack(t)
	s.refused(s.carol.cookie, http.MethodGet, s.marks(s.team), nil, http.StatusNotFound, "space_not_found")
	s.refused(s.carol.cookie, http.MethodPost, s.marks(s.team), map[string]any{"path": "pay", "folder": true}, http.StatusNotFound, "space_not_found")
	s.refused(s.carol.cookie, http.MethodDelete, s.marks(s.team)+"/pay", nil, http.StatusNotFound, "space_not_found")
	s.refused("", http.MethodGet, s.marks(s.team), nil, http.StatusUnauthorized, "not_logged_in")
	if n := s.markRows(s.team) + s.auditCount("agent_private_set") + s.auditCount("agent_private_cleared"); n != 0 {
		t.Fatalf("a non-member left %d rows", n)
	}

	code, body := s.mark(s.bob.cookie, s.team, "pay", true)
	if code != http.StatusCreated || body["path"] != "pay" || body["folder"] != true {
		t.Fatalf("an editor's mark = %d %v", code, body)
	}
	if code, _ := s.mark(s.bob.cookie, s.team, "pay", true); code != http.StatusOK {
		t.Fatalf("the same mark again = %d", code)
	}
	if n := s.auditCount("agent_private_set"); n != 1 {
		t.Fatalf("%d set events after a repeated mark", n)
	}
	row := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_private_set' AND workspace_id = ? AND actor_id = ?
		AND target_type = 'space' AND target_id = ? AND json_extract(details, '$.path') = 'pay'
		AND json_extract(details, '$.folder') = 1 AND json_extract(details, '$.space_id') = ?`, s.one, s.bob.id, s.team, s.team)
	if row != 1 {
		t.Fatal("the set event doesn't say who, where and what")
	}

	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	if code, _ := s.mark(s.carol.cookie, s.team, "contracts/nda.md", false); code != http.StatusCreated {
		t.Fatalf("a reader's mark = %d", code)
	}
	if got := s.markPaths(s.carol.cookie, s.team); strings.Join(got, ",") != "contracts/nda.md,pay" {
		t.Fatalf("the list = %v", got)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodDelete, s.marks(s.team)+"/contracts/nda.md", nil); code != http.StatusNoContent {
		t.Fatalf("a reader's clear = %d", code)
	}
	if n := s.auditCount("agent_private_cleared"); n != 1 {
		t.Fatalf("%d clear events", n)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodDelete, s.marks(s.team)+"/contracts/nda.md", nil); code != http.StatusNoContent {
		t.Fatalf("clearing a path with no mark = %d", code)
	}
	if n := s.auditCount("agent_private_cleared"); n != 1 {
		t.Fatalf("clearing nothing recorded an event: %d", n)
	}
	s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.carol.id)
	s.refused(s.carol.cookie, http.MethodDelete, s.marks(s.team)+"/pay", nil, http.StatusNotFound, "space_not_found")
	if got := s.markPaths(s.bob.cookie, s.team); strings.Join(got, ",") != "pay" {
		t.Fatalf("a removed member changed the marks: %v", got)
	}
}

func TestAMarkInAPrivateSpaceIsItsOwnersAndRecordsNothing(t *testing.T) {
	s := newStack(t)
	if code, _ := s.mark(s.bob.cookie, s.bob.private, "diary.md", false); code != http.StatusCreated {
		t.Fatalf("the owner's mark = %d", code)
	}
	for name, cookie := range map[string]string{"carol": s.carol.cookie, "alice, an admin": s.alice.cookie} {
		s.refused(cookie, http.MethodGet, s.marks(s.bob.private), nil, http.StatusNotFound, "space_not_found")
		s.refused(cookie, http.MethodPost, s.marks(s.bob.private), map[string]any{"path": "other.md"}, http.StatusNotFound, "space_not_found")
		s.refused(cookie, http.MethodDelete, s.marks(s.bob.private)+"/diary.md", nil, http.StatusNotFound, "space_not_found")
		if n := s.markRows(s.bob.private); n != 1 {
			t.Fatalf("%s changed the marks: %d rows", name, n)
		}
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, s.marks(s.bob.private)+"/diary.md", nil); code != http.StatusNoContent {
		t.Fatalf("the owner's clear = %d", code)
	}
	if n := s.auditCount("agent_private_set") + s.auditCount("agent_private_cleared"); n != 0 {
		t.Fatalf("a private space's marks recorded %d events", n)
	}
	s.refused(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/agent-private", s.two, s.team), nil, http.StatusNotFound, "space_not_found")
	s.refused(s.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/agent-private", s.two, s.alicePrivate2), nil, http.StatusNotFound, "workspace_not_found")
}

func TestAMarkNeedsAValidPathAndIsCapped(t *testing.T) {
	s := newStack(t)
	for _, path := range []string{"", "../x", "/abs", "a/./b", ".git/config", "a//b"} {
		code, body := s.mark(s.bob.cookie, s.team, path, false)
		if code != http.StatusBadRequest {
			t.Errorf("path %q = %d %v", path, code, body)
		}
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, s.marks(s.team), map[string]any{"path": "a", "extra": 1}); code != http.StatusBadRequest {
		t.Errorf("an unknown field = %d", code)
	}
	for i := range 500 {
		s.exec(`INSERT INTO agent_private_paths (space_id, generation, path, is_folder)
			SELECT id, generation, ?, 0 FROM spaces WHERE id = ?`, fmt.Sprintf("f%d.md", i), s.team)
	}
	s.refused(s.bob.cookie, http.MethodPost, s.marks(s.team), map[string]any{"path": "one-too-many.md"}, http.StatusConflict, "agent_private_limit")
	if code, _ := s.mark(s.bob.cookie, s.team, "f7.md", false); code != http.StatusOK {
		t.Fatalf("a mark that exists, at the cap = %d", code)
	}
	if n := s.auditCount("agent_private_set"); n != 0 {
		t.Fatalf("refused marks recorded %d events", n)
	}
}

func TestMarksFollowMovesAndGoWithDeletes(t *testing.T) {
	s := newStack(t)
	for _, name := range []string{"Docs/pay.md", "Docs/open.md", "solo.md", "taken.md"} {
		s.put(s.bob.cookie, s.one, s.team, name, "# "+name)
	}
	s.mark(s.bob.cookie, s.team, "Docs/pay.md", false)
	s.mark(s.bob.cookie, s.team, "solo.md", false)
	s.mark(s.bob.cookie, s.team, "Docs", true)
	move := func(from, to string) int {
		code, _ := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/"+from, map[string]any{"to": to})
		return code
	}
	paths := func() string { return strings.Join(s.markPaths(s.bob.cookie, s.team), ",") }

	if code := move("solo.md", "taken.md"); code != http.StatusConflict {
		t.Fatalf("a move onto a file = %d", code)
	}
	if got := paths(); got != "Docs,Docs/pay.md,solo.md" {
		t.Fatalf("a refused move changed the marks: %s", got)
	}
	if code := move("solo.md", "renamed.md"); code != http.StatusOK {
		t.Fatalf("rename = %d", code)
	}
	if got := paths(); got != "Docs,Docs/pay.md,renamed.md" {
		t.Fatalf("after a rename: %s", got)
	}
	if code := move("Docs", "Archive"); code != http.StatusOK {
		t.Fatalf("folder rename = %d", code)
	}
	if got := paths(); got != "Archive,Archive/pay.md,renamed.md" {
		t.Fatalf("after a folder rename: %s", got)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, s.docs(s.one, s.team)+"/renamed.md", nil); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}
	if got := paths(); got != "Archive,Archive/pay.md" {
		t.Fatalf("after a delete: %s", got)
	}
	s.put(s.bob.cookie, s.one, s.team, "renamed.md", "new")
	if got := paths(); got != "Archive,Archive/pay.md" {
		t.Fatalf("a new file at a deleted file's path inherited its mark: %s", got)
	}
}

func TestAMarkIsRefusedForASpaceThatIsNotTheOneTheCallerWasChecked(t *testing.T) {
	s := newStack(t)
	service := agentprivate.New(s.db, access.New(s.db, nil))
	ctx := context.Background()
	team := access.Space{ID: s.team, WorkspaceID: s.one, Kind: access.Shared, Generation: s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team)}
	if _, _, err := service.Set(ctx, team, s.bob.id, "ok.md", false); err != nil {
		t.Fatal(err)
	}
	elsewhere, replaced := team, team
	elsewhere.WorkspaceID = s.two
	replaced.Generation++
	for name, sp := range map[string]access.Space{"another workspace": elsewhere, "another generation": replaced} {
		if _, _, err := service.Set(ctx, sp, s.bob.id, "no.md", false); !errors.Is(err, access.ErrNotFound) {
			t.Errorf("a mark in %s: %v", name, err)
		}
		if err := service.Clear(ctx, sp, s.bob.id, "ok.md"); !errors.Is(err, access.ErrNotFound) {
			t.Errorf("clearing a mark in %s: %v", name, err)
		}
		if _, err := service.List(ctx, sp, s.bob.id); !errors.Is(err, access.ErrNotFound) {
			t.Errorf("listing the marks in %s: %v", name, err)
		}
	}
	if got := s.markPaths(s.bob.cookie, s.team); strings.Join(got, ",") != "ok.md" {
		t.Fatalf("the marks = %v", got)
	}
	if _, err := s.db.Exec(`INSERT INTO agent_private_paths (space_id, generation, path, is_folder) VALUES (?, ?, 'x', 0)`, s.team, replaced.Generation); err == nil {
		t.Fatal("a mark for a generation the space doesn't have was stored")
	}
	if hidden, err := agentprivate.Hidden(ctx, s.db, replaced, "ok.md"); err != nil || hidden {
		t.Fatalf("a space of another generation matches the mark: %v, %v", hidden, err)
	}
}
