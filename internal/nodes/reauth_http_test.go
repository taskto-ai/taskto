package nodes

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.s.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestCreatingACodeNeedsThePasswordAndAFullQuotaIsSaid(t *testing.T) {
	f := newFixture(t)
	for _, body := range []string{``, `{}`, `{"password":""}`, `{"password":"wrong"}`} {
		if w := f.request("POST", "/api/me/nodes/pairing", body, 1, "192.0.2.1:1"); w.Code != 400 && w.Code != 403 {
			t.Errorf("%q: %d", body, w.Code)
		}
	}
	if f.count(`SELECT count(*) FROM node_pairings`) != 0 || f.count(`SELECT count(*) FROM audit_events WHERE action='node_pairing_created'`) != 0 {
		t.Fatal("a refused request left a code or an audit row")
	}
	for range 3 {
		f.code(1)
	}
	w := f.request("POST", "/api/me/nodes/pairing", pairBody, 1, "192.0.2.1:1")
	if w.Code != 409 || !strings.Contains(w.Body.String(), "node_pairing_limit") {
		t.Fatalf("a fourth code: %d %s", w.Code, w.Body)
	}
	if f.count(`SELECT count(*) FROM node_pairings`) != 3 {
		t.Fatal("the quota was passed")
	}
}

func TestConfirmingNeedsThePasswordAndAPasswordlessAccountIsRefused(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	path := fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID)
	for _, body := range []string{`{"workspaces":[1]}`, `{"password":"wrong","workspaces":[1]}`} {
		if w := f.request("POST", path, body, 1, "192.0.2.1:1"); w.Code != 400 && w.Code != 403 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if f.count(`SELECT count(*) FROM nodes WHERE confirmed_at IS NOT NULL`) != 0 || f.count(`SELECT count(*) FROM node_workspaces`) != 0 || f.count(`SELECT count(*) FROM audit_events WHERE action IN ('node_paired','node_workspaces_changed')`) != 0 {
		t.Fatal("a refused confirmation changed something")
	}
	mustExec(t, f.s.db, `UPDATE users SET password_hash='' WHERE id=1`)
	w := f.request("POST", path, `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "reauth_unavailable") {
		t.Fatalf("no password: %d %s", w.Code, w.Body)
	}
}

func TestAConfirmationWithARefusedWorkspaceRollsBackEverything(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	path := fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID)
	if w := f.request("POST", path, `{"password":"`+testPassword+`","workspaces":[1,4]}`, 1, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("a workspace of another person: %d", w.Code)
	}
	if f.count(`SELECT count(*) FROM nodes WHERE confirmed_at IS NOT NULL`) != 0 || f.count(`SELECT count(*) FROM node_workspaces`) != 0 || f.count(`SELECT count(*) FROM audit_events WHERE action IN ('node_paired','node_workspaces_changed')`) != 0 {
		t.Fatal("a refused confirmation left something")
	}
	if w := f.request("POST", path, `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("the same node can still be confirmed: %d", w.Code)
	}
}

func TestAPasswordOfTheLongestSizeFitsTheBody(t *testing.T) {
	f := newFixture(t)
	body := `{"password":"` + strings.Repeat(`\u0001`, 1024) + `"}`
	if len(body) < 4097 {
		t.Fatalf("the body is only %d bytes", len(body))
	}
	if w := f.request("POST", "/api/me/nodes/pairing", body, 1, "192.0.2.1:1"); w.Code != 403 || !strings.Contains(w.Body.String(), "wrong_password") {
		t.Fatalf("a long password: %d %s", w.Code, w.Body)
	}
}

func TestRenamingChecksTheOwnerTheNameAndTheNodesState(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	path := fmt.Sprintf("/api/me/nodes/%d", n.NodeID)
	rename := func(user int, name string) int {
		return f.request("PATCH", path, fmt.Sprintf(`{"name":%q}`, name), user, "192.0.2.1:1").Code
	}
	name := func() string {
		var s string
		if err := f.s.db.QueryRow(`SELECT name FROM nodes WHERE id=?`, n.NodeID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if rename(2, "mine") != 404 || name() != "laptop" {
		t.Fatal("another person renamed it")
	}
	code := f.code(1)
	for _, bad := range []string{"", "   ", strings.Repeat("a", 201), strings.Repeat("é", 101), "a\x00b", "a\nb", "\xff", strings.ToLower(code), "my " + code + " box"} {
		if got := rename(1, bad); got != 400 || name() != "laptop" {
			t.Errorf("%q: %d, name %q", bad, got, name())
		}
	}
	if rename(1, "  é desk  ") != 204 || name() != "é desk" {
		t.Fatalf("a valid name: %q", name())
	}
	if f.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'node_%' AND action <> 'node_pairing_created'`) != 0 {
		t.Fatal("a rename was audited")
	}
	f.s.now = func() time.Time { return time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC) }
	if rename(1, "late") != 404 || name() != "é desk" {
		t.Fatal("an expired pending node was renamed")
	}
	f.s.now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	if w := f.request("POST", path+"/confirm", `{"password":"`+testPassword+`","workspaces":[]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("confirm: %d", w.Code)
	}
	f.s.now = func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }
	if rename(1, "kept") != 204 || name() != "kept" {
		t.Fatal("a confirmed node stopped being renameable")
	}
	if w := f.request("DELETE", path, "", 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if rename(1, "gone") != 404 || name() != "kept" {
		t.Fatal("a removed node was renamed")
	}
}

func TestRenameChecksTheNodeAgainInsideItsOwnWrite(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	mustExec(t, f.s.db, `UPDATE nodes SET removed_at=1 WHERE id=?`, n.NodeID)
	if err := f.s.Rename(t.Context(), 1, n.NodeID, "late"); !errors.Is(err, ErrRefused) {
		t.Fatalf("renaming a removed node: %v", err)
	}
	mustExec(t, f.s.db, `UPDATE nodes SET removed_at=NULL WHERE id=?`, n.NodeID)
	mustExec(t, f.s.db, `UPDATE nodes SET identity='stale' WHERE id=?`, n.NodeID)
	if err := f.s.Rename(t.Context(), 1, n.NodeID, "late"); !errors.Is(err, ErrRefused) {
		t.Fatalf("renaming after the identity changed: %v", err)
	}
}

func TestAForeignOrAbsentNodeIsNotFoundBeforeAnyCredentialIsAsked(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	for _, id := range []int64{n.NodeID, n.NodeID + 100} {
		path := fmt.Sprintf("/api/me/nodes/%d/confirm", id)
		for _, body := range []string{`{}`, `{"password":"wrong","workspaces":[]}`, `{"password":"` + testPassword + `","workspaces":[]}`, `[`} {
			for range 12 {
				if w := f.request("POST", path, body, 2, "192.0.2.1:1"); w.Code != 404 {
					t.Fatalf("%s %s: %d", path, body, w.Code)
				}
			}
		}
	}
	if w := f.request("POST", "/api/me/nodes/pairing", pairBody, 2, "192.0.2.1:1"); w.Code != 201 {
		t.Fatalf("a foreign attempt spent the person's own password budget: %d", w.Code)
	}
	if f.count(`SELECT count(*) FROM nodes WHERE confirmed_at IS NOT NULL`) != 0 {
		t.Fatal("a foreign confirmation confirmed")
	}
}

func TestRenameRefusesInvalidUTF8SentAsRawBytes(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	path := fmt.Sprintf("/api/me/nodes/%d", n.NodeID)
	for _, name := range []string{"a\xffb", "\xc3", "a�b"} {
		w := f.request("PATCH", path, `{"name":"`+name+`"}`, 1, "192.0.2.1:1")
		var got string
		if err := f.s.db.QueryRow(`SELECT name FROM nodes WHERE id=?`, n.NodeID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if w.Code != 400 || !strings.Contains(w.Body.String(), "node_name_invalid") || got != "laptop" {
			t.Errorf("%q: %d %s, name %q", name, w.Code, w.Body, got)
		}
	}
}

func TestRenamingAForeignOrAbsentNodeIsNotFoundBeforeTheBodyIsRead(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	for _, id := range []int64{n.NodeID, n.NodeID + 100} {
		path := fmt.Sprintf("/api/me/nodes/%d", id)
		for _, body := range []string{`{"name":""}`, `{"name":"ok"}`, `[`} {
			if w := f.request("PATCH", path, body, 2, "192.0.2.1:1"); w.Code != 404 {
				t.Fatalf("%s %s: %d", path, body, w.Code)
			}
		}
	}
}

func TestRenameWritesOnlyTheOwnersNodeThatWasNamed(t *testing.T) {
	f := newFixture(t)
	first := f.pair(1, "192.0.2.2:1")
	second := f.pair(1, "192.0.2.3:1")
	name := func(id int64) string {
		var s string
		if err := f.s.db.QueryRow(`SELECT name FROM nodes WHERE id=?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	mustExec(t, f.s.db, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE id=?`, first.NodeID)
	if err := f.s.Rename(t.Context(), 2, first.NodeID, "taken"); !errors.Is(err, ErrRefused) || name(first.NodeID) != "laptop" {
		t.Fatalf("a person who isn't the owner renamed it: %v, %q", err, name(first.NodeID))
	}
	mustExec(t, f.s.db, `UPDATE nodes SET identity=(SELECT cli_identity FROM users WHERE id=1) WHERE id=?`, first.NodeID)
	if err := f.s.Rename(t.Context(), 1, first.NodeID, "desk"); err != nil {
		t.Fatal(err)
	}
	if name(first.NodeID) != "desk" || name(second.NodeID) != "laptop" {
		t.Fatalf("names: %q and %q", name(first.NodeID), name(second.NodeID))
	}
}
