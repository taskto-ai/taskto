package credscan_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/credscan"
)

type fixture struct {
	Name   string   `json:"name"`
	Parts  []string `json:"parts"`
	Server bool     `json:"server"`
	Web    bool     `json:"web"`
}

func fixtures(t *testing.T) []fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []fixture
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestLikelyMatchesTheTable(t *testing.T) {
	for _, c := range fixtures(t) {
		t.Run(c.Name, func(t *testing.T) {
			if got := credscan.Likely(strings.Join(c.Parts, "")); got != c.Server {
				t.Errorf("Likely = %v, want %v", got, c.Server)
			}
		})
	}
}

func TestEverythingTheServerRefusesTheBrowserOffersToSave(t *testing.T) {
	for _, c := range fixtures(t) {
		if c.Server && !c.Web {
			t.Errorf("%s: the server refuses it but the browser does not offer to save it", c.Name)
		}
	}
}
