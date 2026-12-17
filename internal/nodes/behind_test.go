package nodes

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func listedNodes(t *testing.T, e *tunnelEnv) []Node {
	t.Helper()
	w := e.request("GET", "/api/me/nodes", "", 1, owner)
	if w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var list NodeList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	return list.Nodes
}

func TestAComputerIsBehindOnlyWhenItsVersionIsOlderThanTheServers(t *testing.T) {
	for name, tc := range map[string]struct {
		server, node string
		behind       bool
	}{
		"older patch":         {"v1.4.0", "v1.3.9", true},
		"the same":            {"v1.4.0", "v1.4.0", false},
		"newer":               {"v1.4.0", "v1.5.0", false},
		"a dev server":        {"dev", "v1.3.9", false},
		"no server version":   {"", "v1.3.9", false},
		"a node of a branch":  {"v1.4.0", "unknown", false},
		"ten against nine":    {"v1.10.0", "v1.9.0", true},
		"a text that is junk": {"v1.4.0", "v1.4", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTunnelEnv(t)
			if tc.server != "" {
				e.s.SetServerVersion(tc.server)
			}
			if _, err := e.raw.Exec(`UPDATE nodes SET version=? WHERE id=?`, tc.node, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
			nodes := listedNodes(t, e)
			if len(nodes) != 1 || nodes[0].Behind != tc.behind {
				t.Fatalf("nodes = %+v, want behind %v", nodes, tc.behind)
			}
		})
	}
}

func TestAConnectingNodeUpdatesItsRecordedVersionOnlyWithAValidOne(t *testing.T) {
	for _, tc := range []struct {
		sent, stored string
	}{
		{strings.Repeat("v", 101), "v1.0.0"}, {"v1 2", "v1.0.0"}, {"", "v1.0.0"}, {"v1.4.0", "v1.4.0"},
	} {
		t.Run(fmt.Sprintf("%.12q", tc.sent), func(t *testing.T) {
			e := newTunnelEnv(t)
			e.s.SetServerVersion("v1.4.0")
			if _, err := e.raw.Exec(`UPDATE nodes SET version='v1.0.0' WHERE id=?`, e.node.NodeID); err != nil {
				t.Fatal(err)
			}
			if !listedNodes(t, e)[0].Behind {
				t.Fatal("the old version is not behind")
			}
			r := e.post(e.node.Credential, fmt.Sprintf(`{"protocol":1,"version":%q}`, tc.sent))
			if r.status != 201 {
				t.Fatalf("connect: %d %s", r.status, r.body)
			}
			var stored string
			if err := e.raw.QueryRow(`SELECT version FROM nodes WHERE id=?`, e.node.NodeID).Scan(&stored); err != nil || stored != tc.stored {
				t.Fatalf("the version is %q, %v, want %q", stored, err, tc.stored)
			}
			if got := listedNodes(t, e)[0].Behind; got != (tc.stored == "v1.0.0") {
				t.Errorf("behind = %v", got)
			}
		})
	}
}

func TestAnotherUsersNodeVersionIsNeverListed(t *testing.T) {
	e := newTunnelEnv(t)
	e.s.SetServerVersion("v1.4.0")
	w := e.request("GET", "/api/me/nodes", "", 2, owner)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"behind":true`) {
		t.Fatalf("another account's list: %d %s", w.Code, w.Body)
	}
}
