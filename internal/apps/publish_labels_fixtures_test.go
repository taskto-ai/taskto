package apps

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishLabelFixturesAreDefinitionsTheServerAccepts(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("testdata", "publish-labels", "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, name := range names {
		t.Run(filepath.Base(name), func(t *testing.T) {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			var def Definition
			if err := json.Unmarshal(raw, &def); err != nil {
				t.Fatal(err)
			}
			if _, err := def.Check(); err != nil {
				t.Fatalf("the server refuses the fixture: %v", err)
			}
		})
	}
}
