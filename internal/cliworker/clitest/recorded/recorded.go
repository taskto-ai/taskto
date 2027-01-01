package recorded

import (
	"bytes"
	"embed"
	"encoding/json"
	"path"
	"testing"
)

//go:embed *.jsonl
var files embed.FS

type Turn struct {
	Case    string   `json:"case"`
	Limited bool     `json:"limited"`
	Lines   []string `json:"lines"`
}

func Limits(t testing.TB, cli string) []Turn {
	t.Helper()
	entries, err := files.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var turns []Turn
	for _, entry := range entries {
		if ok, _ := path.Match(cli+"-*.jsonl", entry.Name()); !ok {
			continue
		}
		b, err := files.ReadFile(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		for line := range bytes.Lines(b) {
			var turn Turn
			if err := json.Unmarshal(line, &turn); err != nil {
				t.Fatal(err)
			}
			turns = append(turns, turn)
		}
	}
	if len(turns) == 0 {
		t.Fatalf("no recorded turns of %s", cli)
	}
	return turns
}

func Limit(t testing.TB, cli, name string) Turn {
	t.Helper()
	for _, turn := range Limits(t, cli) {
		if turn.Case == name {
			return turn
		}
	}
	t.Fatalf("no recorded turn %q of %s", name, cli)
	return Turn{}
}
