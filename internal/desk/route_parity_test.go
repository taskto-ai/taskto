package desk

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type routeCases struct {
	Workspace int64 `json:"workspace"`
	Cases     []struct {
		Path  string `json:"path"`
		Valid bool   `json:"valid"`
	} `json:"cases"`
}

func loadRouteTable(t *testing.T) routeCases {
	t.Helper()
	raw, err := os.ReadFile("testdata/route_paths.json")
	if err != nil {
		t.Fatal(err)
	}
	var table routeCases
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	return table
}

func TestTheRoutePathTableHasAnAcceptedAndARefusedItemForEveryRoute(t *testing.T) {
	table := loadRouteTable(t)
	for _, route := range []string{"home", "conversations", "knowledge", "boards", "apps", "files", "notifications", "settings", "admin", "server"} {
		accepted, refused := 0, 0
		for _, c := range table.Cases {
			if !strings.HasPrefix(c.Path, "/w/12/"+route+"/") {
				continue
			}
			if c.Valid {
				accepted++
			} else {
				refused++
			}
		}
		if accepted == 0 || refused == 0 {
			t.Fatalf("route %q has %d accepted and %d refused item paths in the table", route, accepted, refused)
		}
	}
}

func TestCheckAgreesWithTheRoutePathTableTheWebAppShares(t *testing.T) {
	table := loadRouteTable(t)
	if len(table.Cases) < 40 {
		t.Fatalf("the table has %d cases", len(table.Cases))
	}
	prefix := "/w/12/apps/"
	long := []struct {
		Path  string
		Valid bool
	}{
		{prefix + strings.Repeat("a", 512-len(prefix)), true},
		{prefix + strings.Repeat("a", 513-len(prefix)), false},
		{prefix + strings.Repeat("é", 250), true},
		{prefix + strings.Repeat("é", 251), false},
	}
	for _, c := range table.Cases {
		long = append(long, struct {
			Path  string
			Valid bool
		}{c.Path, c.Valid})
	}
	for _, c := range long {
		body, err := json.Marshal(layout{V: 1, Focus: "g1", Root: &node{Group: "g1", Active: "t1", Tabs: []tab{{ID: "t1", Path: c.Path}}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = Check(table.Workspace, body)
		if (err == nil) != c.Valid {
			t.Fatalf("Check(%q) = %v, want valid %v", c.Path, err, c.Valid)
		}
	}
}
