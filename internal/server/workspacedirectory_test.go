package server

import (
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"testing"
)

func directoryPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/workspace-directory", ws) }

func directoryEntries(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	list, ok := body["workspaces"].([]any)
	if !ok {
		t.Fatalf("no workspaces in %v", body)
	}
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		out = append(out, e.(map[string]any))
	}
	return out
}

func TestWorkspaceDirectoryIsForTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	cases := map[string]struct {
		call func() (int, map[string]any)
		code int
		want string
	}{
		"the operator": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodGet, directoryPath(s.one), nil)
		}, http.StatusOK, ""},
		"the operator in another workspace": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodGet, directoryPath(s.two), nil)
		}, http.StatusOK, ""},
		"a member": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, directoryPath(s.one), nil)
		}, http.StatusForbidden, "admin_only"},
		"an admin of a workspace they made": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, directoryPath(bobs), nil)
		}, http.StatusForbidden, "operator_only"},
		"an outsider": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, directoryPath(s.two), nil)
		}, http.StatusNotFound, ""},
		"nobody": {func() (int, map[string]any) {
			return s.browser("", http.MethodGet, directoryPath(s.one), nil)
		}, http.StatusUnauthorized, "not_logged_in"},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodGet, directoryPath(s.one), nil)
		}, http.StatusForbidden, "token_refused"},
		"a write": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPost, directoryPath(s.one), map[string]any{})
		}, http.StatusNotFound, ""},
	}
	for name, c := range cases {
		code, body := c.call()
		if code != c.code {
			t.Errorf("%s: %d %v, want %d", name, code, body, c.code)
			continue
		}
		if c.want != "" && body["code"] != c.want {
			t.Errorf("%s: code %v, want %s", name, body["code"], c.want)
		}
		if code != http.StatusOK && body["workspaces"] != nil {
			t.Errorf("%s: the directory reached a refused request: %v", name, body)
		}
	}
}

func TestWorkspaceDirectoryIsNeverCached(t *testing.T) {
	s := newStack(t)
	rec := s.request(http.MethodGet, directoryPath(s.one), nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestWorkspaceDirectoryCountsEveryWorkspacesMembersAndSharedSpaces(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	newSpace := func(cookie string, ws int64, name string) int64 {
		code, sp := s.browser(cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces", ws), map[string]any{"name": name})
		if code != http.StatusCreated {
			t.Fatalf("create space = %d %v", code, sp)
		}
		return id(sp["id"])
	}
	newSpace(s.bob.cookie, bobs, "Bob's shared")
	newSpace(s.alice.cookie, s.two, "Two's shared")
	archived := newSpace(s.alice.cookie, s.two, "Two's second")
	s.exec(`UPDATE spaces SET archived_at = '2026-12-01T00:00:00Z' WHERE id = ?`, archived)

	code, body := s.browser(s.alice.cookie, http.MethodGet, directoryPath(s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	got := map[string][2]float64{}
	for _, e := range directoryEntries(t, body) {
		got[e["name"].(string)] = [2]float64{e["members"].(float64), e["shared_spaces"].(float64)}
		if created, _ := e["created_at"].(string); created == "" {
			t.Errorf("%v has no creation time", e)
		}
	}
	want := map[string][2]float64{
		"One":   {3, 2},
		"Two":   {1, 2},
		"Bob's": {1, 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("directory %v, want %v", got, want)
	}
}

func TestWorkspaceDirectoryAnswersWithNothingBeyondTheListedFields(t *testing.T) {
	s := newStack(t)
	code, body := s.browser(s.alice.cookie, http.MethodGet, directoryPath(s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if len(body) != 1 {
		t.Errorf("top-level fields %v", body)
	}
	entries := directoryEntries(t, body)
	if len(entries) != 2 {
		t.Fatalf("%d entries, want 2", len(entries))
	}
	for _, e := range entries {
		var keys []string
		for k := range e {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if want := []string{"created_at", "deletion", "id", "is_setup", "members", "name", "shared_spaces"}; !reflect.DeepEqual(keys, want) {
			t.Errorf("fields %v, want %v", keys, want)
		}
	}
}

func TestWorkspaceDirectoryRefusesADisabledOperatorsKeptSession(t *testing.T) {
	s := newStack(t)
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	code, body := s.browser(s.alice.cookie, http.MethodGet, directoryPath(s.one), nil)
	if code != http.StatusUnauthorized || body["code"] != "not_logged_in" || body["workspaces"] != nil {
		t.Fatalf("a disabled operator's kept session: %d %v", code, body)
	}
}

func TestWorkspaceDirectoryShowsAPendingDeletionAndNothingOfACancelledOne(t *testing.T) {
	s := holdsStack(t)
	byName := func() map[string]map[string]any {
		code, body := s.browser(s.alice.cookie, http.MethodGet, directoryPath(s.one), nil)
		if code != http.StatusOK {
			t.Fatalf("%d %v", code, body)
		}
		out := map[string]map[string]any{}
		for _, e := range directoryEntries(t, body) {
			out[e["name"].(string)] = e
		}
		return out
	}
	before := byName()
	if before["One"]["is_setup"] != true || before["Two"]["is_setup"] != false || id(before["Two"]["id"]) != s.two {
		t.Fatalf("identities %v", before)
	}
	if before["Two"]["deletion"] != nil {
		t.Fatalf("a workspace with no request has %v", before["Two"]["deletion"])
	}
	requested := s.requestWorkspaceDeletion()
	got := byName()["Two"]["deletion"].(map[string]any)
	if len(got) != 4 || got["state"] != "requested" || got["purge_after"] != requested["purge_after"] || got["purge_blocked"] != nil || got["purge_checked_at"] != nil {
		t.Fatalf("pending deletion %v, want state requested, purge_after %v and no purge reason", got, requested["purge_after"])
	}
	s.exec(`UPDATE workspace_deletions SET purge_blocked = 'backup_pending', purge_checked_at = '2027-01-20T02:15:00.000Z' WHERE workspace_id = ?`, s.two)
	got = byName()["Two"]["deletion"].(map[string]any)
	if got["purge_blocked"] != "backup_pending" || got["purge_checked_at"] != "2027-01-20T02:15:00.000Z" {
		t.Fatalf("pending deletion %v, want the reason of the last pass", got)
	}
	if byName()["One"]["deletion"] != nil {
		t.Fatal("the setup workspace shows a deletion")
	}
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, s.wsDeletionPath(s.two), map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("cancel = %d %v", code, body)
	}
	if byName()["Two"]["deletion"] != nil {
		t.Fatalf("a cancelled request still shows %v", byName()["Two"]["deletion"])
	}
}

func TestMeFlagsASuspendedWorkspaceAndOnlyThat(t *testing.T) {
	s := holdsStack(t)
	s.workspaceTwoTeam(s.bob, s.carol)
	suspended := func(cookie string) map[int64]bool {
		code, body := s.browser(cookie, http.MethodGet, "/api/me", nil)
		if code != http.StatusOK {
			t.Fatalf("/api/me = %d %v", code, body)
		}
		out := map[int64]bool{}
		for _, w := range body["workspaces"].([]any) {
			entry := w.(map[string]any)
			flag, ok := entry["suspended"].(bool)
			if !ok {
				t.Fatalf("workspace %v has no suspended flag", entry)
			}
			out[id(entry["id"])] = flag
		}
		return out
	}
	for _, cookie := range []string{s.bob.cookie, s.alice.cookie} {
		for ws, flag := range suspended(cookie) {
			if flag {
				t.Fatalf("workspace %d is suspended before any request", ws)
			}
		}
	}
	s.requestWorkspaceDeletion()
	for _, cookie := range []string{s.bob.cookie, s.alice.cookie} {
		got := suspended(cookie)
		if !got[s.two] || got[s.one] {
			t.Fatalf("suspension %v, want only workspace %d", got, s.two)
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, s.wsDeletionPath(s.two), map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("cancel = %d %v", code, body)
	}
	if suspended(s.bob.cookie)[s.two] {
		t.Fatal("a cancelled request still suspends the workspace")
	}
}
