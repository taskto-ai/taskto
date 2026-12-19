package agenttools

import (
	"net/http"
	"testing"
)

func (w *world) counted(user int64, tool string) int64 {
	w.t.Helper()
	var n int64
	if err := w.db.QueryRow(`SELECT ifnull(sum(count), 0) FROM agent_activity_daily WHERE user_id = ? AND kind = 'tool' AND name = ?`, user, tool).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestEachCallThatRunsIsCountedForItsCallerAndNothingElseIsKept(t *testing.T) {
	w := newWorld(t)
	for range 2 {
		if code, out := w.call(w.aliceConv, "list_spaces", map[string]any{}); code != http.StatusOK {
			t.Fatalf("list_spaces = %d %v", code, out)
		}
	}
	if code, _ := w.call(w.bobConv, "list_spaces", map[string]any{}); code != http.StatusOK {
		t.Fatal("bob's call failed")
	}
	if got := w.counted(w.alice, "list_spaces"); got != 2 {
		t.Fatalf("alice's calls = %d", got)
	}
	if got := w.counted(w.bob, "list_spaces"); got != 1 {
		t.Fatalf("bob's calls = %d", got)
	}
	if code, _ := w.call(w.aliceConv, "no_such_tool", map[string]any{}); code != http.StatusNotFound {
		t.Fatalf("an unknown tool = %d", code)
	}
	var names int64
	if err := w.db.QueryRow(`SELECT count(DISTINCT name) FROM agent_activity_daily`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if names != 1 {
		t.Fatalf("%d distinct names counted: a call that never reached a tool was kept", names)
	}
}
