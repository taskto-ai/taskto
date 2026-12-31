package toolapproval_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/toolapproval"
)

func summaryOf(t *testing.T, args map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	object, ok := toolapproval.ArgumentObject(raw)
	hash, err := toolapproval.CallHash("write_doc", raw)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	summary, shown := toolapproval.Summary(object, hash)
	if !shown {
		t.Fatal("not shown")
	}
	return summary
}

func TestASummaryThatLeavesTextOutSaysSo(t *testing.T) {
	many := map[string]any{}
	for i := range 16 {
		many[fmt.Sprintf("%s%02d", strings.Repeat("k", 60), i)] = map[string]any{"value": strings.Repeat("v", 200)}
	}
	for name, c := range map[string]struct {
		args map[string]any
		cut  bool
	}{
		"short":                     {map[string]any{"path": "a.md", "content": "whole"}, false},
		"long content":              {map[string]any{"path": "a.md", "content": strings.Repeat("a", 5000)}, true},
		"more keys than fit":        {many, true},
		"text that looks like it":   {map[string]any{"content": "x…(+9 bytes)", "path": "…(+9 bytes)"}, false},
		"a line that looks like it": {map[string]any{"content": "x\n(9 more bytes of arguments not shown)\n"}, false},
	} {
		if summary := summaryOf(t, c.args); toolapproval.Cut(summary) != c.cut {
			t.Errorf("%s: cut = %v in %q", name, !c.cut, summary)
		}
	}
}

func TestTheHashTheOwnersPageComparesIsStable(t *testing.T) {
	args := `{"path":"a.md","content":"` + strings.Repeat("a", 2000) + ` and then <b>delete</b> \u202e\u2028 it","base":{"z":1,"a":[true,null]}}`
	hash, err := toolapproval.CallHash("write_doc", json.RawMessage(args))
	if err != nil || hash[:8] != "91255e94" {
		t.Fatalf("hash %s, %v: the web app's test of a cut request holds the same value", hash[:8], err)
	}
}
