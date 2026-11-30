package datasource

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the kinds golden file")

func kindsListing() map[string][]string {
	out := map[string][]string{}
	for kind, spec := range Specs() {
		outputs := []string{}
		for name := range spec.Outputs {
			outputs = append(outputs, name)
		}
		slices.Sort(outputs)
		out[string(kind)] = outputs
	}
	return out
}

func TestKindsGoldenListsEveryKindAndOutputTheWebAppLabels(t *testing.T) {
	want, err := json.MarshalIndent(kindsListing(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	path := filepath.Join("testdata", "kinds.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s is stale: run go test ./internal/datasource -run TestKindsGolden -update\n got: %s\nwant: %s", path, got, want)
	}
}
