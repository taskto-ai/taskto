package browser

import (
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodeactivity"
)

func TestAPausedComputerStartsNoBrowserAndKeepsTheOneThatIsOpen(t *testing.T) {
	for _, hold := range []nodeactivity.Hold{nodeactivity.Paused, nodeactivity.UnsafeAccount} {
		t.Run(string(hold), func(t *testing.T) { startsNoBrowser(t, hold) })
	}
}

func startsNoBrowser(t *testing.T, hold nodeactivity.Hold) {
	f := &nodeFake{status: map[Kind]State{Testing: {Available: true, Running: true}, Personal: {Available: true}}}
	srv := nodeServer(t, f, nil, WithHold(func() nodeactivity.Hold { return hold }))
	call := func(path, body string) (int, string) {
		return nodeCall(t, srv, "POST", "/browser/users/7/"+path, body, nil)
	}
	for path, body := range map[string]string{"start": `{"browser":"personal"}`, "do": `{"browser":"personal","op":"open","url":"https://example.com"}`} {
		if status, text := call(path, body); status != http.StatusConflict || !strings.Contains(text, `"code":"`+string(hold)+`"`) {
			t.Errorf("%s: %d %s", path, status, text)
		}
	}
	for path, body := range map[string]string{"stop": `{"browser":"personal"}`, "start": `{"browser":"testing"}`, "do": `{"browser":"testing","op":"open","url":"https://example.com"}`} {
		if status, text := call(path, body); status >= 300 {
			t.Errorf("%s: %d %s", path, status, text)
		}
	}
	if status, text := call("do", `{"browser":"personal","op":"tabs"}`); status != http.StatusOK {
		t.Errorf("tabs: %d %s", status, text)
	}
	if calls := strings.Join(f.calls, " "); strings.Contains(calls, "start personal") {
		t.Fatal(calls)
	}
}
