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

func TestCheckAgreesWithTheRoutePathTableTheWebAppShares(t *testing.T) {
	raw, err := os.ReadFile("testdata/route_paths.json")
	if err != nil {
		t.Fatal(err)
	}
	var table routeCases
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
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
