package nodes

import (
	"encoding/json"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func (f *fixture) pairAs(user int, install string) PairedNode {
	f.t.Helper()
	field := ""
	if install != "" {
		field = fmt.Sprintf(`,"install":%q`, install)
	}
	body := fmt.Sprintf(`{"code":%q,"name":"laptop","os":"linux","version":"1"%s}`, f.code(user), field)
	w := f.request("POST", "/node/pair", body, 0, "192.0.2.2:1")
	if w.Code != 201 {
		f.t.Fatalf("redeem: %d %s", w.Code, w.Body)
	}
	var n PairedNode
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) listed(user int, node int64) Node {
	f.t.Helper()
	w := f.request("GET", "/api/me/nodes", "", user, owner)
	if w.Code != 200 {
		f.t.Fatalf("list: %d", w.Code)
	}
	var list NodeList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		f.t.Fatal(err)
	}
	for _, n := range list.Nodes {
		if n.ID == node {
			return n
		}
	}
	f.t.Fatalf("node %d is not listed", node)
	return Node{}
}

func TestAComputerPairedWithoutAnInstallKindIsProtected(t *testing.T) {
	f := newFixture(t)
	n := f.pairAs(1, "")
	if got := f.listed(1, n.NodeID).Install; got != InstallProtected {
		t.Fatalf("install = %q", got)
	}
}

func TestAComputerPairedAsTheUserIsListedAsUser(t *testing.T) {
	f := newFixture(t)
	n := f.pairAs(1, "user")
	if got := f.listed(1, n.NodeID).Install; got != InstallUser {
		t.Fatalf("install = %q", got)
	}
}

func TestAnUnknownInstallKindIsRefusedAndStoresNothing(t *testing.T) {
	for _, kind := range []string{"root", "User", "protected ", "1"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			body := fmt.Sprintf(`{"code":%q,"name":"laptop","os":"linux","version":"1","install":%q}`, f.code(1), kind)
			if w := f.request("POST", "/node/pair", body, 0, "192.0.2.2:1"); w.Code != 404 {
				t.Errorf("%d", w.Code)
			}
			if n := f.count(`SELECT count(*) FROM nodes`); n != 0 {
				t.Fatalf("%d computers were stored", n)
			}
		})
	}
}

func TestTheInstallKindIsInTheConfirmationsAuditEvent(t *testing.T) {
	for _, kind := range []string{"user", "protected"} {
		f := newFixture(t)
		n := f.pairAs(1, kind)
		body := fmt.Sprintf(`{"password":%q,"workspaces":[1]}`, testPassword)
		if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), body, 1, owner); w.Code != 204 {
			t.Fatalf("confirm: %d", w.Code)
		}
		rows, err := audit.List(t.Context(), f.s.db, audit.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range rows {
			if row.Action == audit.NodePaired {
				found = true
				if got := row.Details["install"]; got != kind {
					t.Errorf("%s: audit install = %v", kind, got)
				}
			}
		}
		if !found {
			t.Errorf("%s: no node_paired event", kind)
		}
	}
}

func TestAnotherPersonDoesNotSeeTheInstallKindOfMyComputer(t *testing.T) {
	f := newFixture(t)
	n := f.pairAs(1, "user")
	w := f.request("GET", "/api/me/nodes", "", 2, owner)
	if w.Code != 200 {
		t.Fatalf("list: %d", w.Code)
	}
	var list NodeList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, other := range list.Nodes {
		if other.ID == n.NodeID {
			t.Fatal("another person's computer is listed")
		}
	}
}
