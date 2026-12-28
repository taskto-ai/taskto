//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/nodes"
)

const modelTestKey = "the-key-of-the-test-0001"

type modelRun struct {
	open  func() (*nodes.NodeState, error)
	in    string
	typed bool
}

func (m modelRun) run(args ...string) (string, error) {
	var out bytes.Buffer
	err := modelCommand{in: strings.NewReader(m.in), typed: func() bool { return m.typed }, out: &out, open: m.open}.run(args)
	return out.String(), err
}

func TestTheModelCommandSetsShowsAndTurnsOff(t *testing.T) {
	m := modelRun{open: openTempState(t), in: modelTestKey + "\n"}
	ok := func(args ...string) string {
		t.Helper()
		out, err := m.run(args...)
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		if strings.Contains(out, modelTestKey) {
			t.Fatalf("%q prints the key: %q", args, out)
		}
		return out
	}
	for _, step := range []struct {
		do         []string
		show, json string
	}{
		{nil, "off\n", `{"on":false,"program":"","address":"","key":false}` + "\n"},
		{[]string{"set", "ollama"}, "on ollama 127.0.0.1:11434\n", `{"on":true,"program":"ollama","address":"127.0.0.1:11434","key":false}` + "\n"},
		{[]string{"set", "lmstudio", "--key-stdin"}, "on lmstudio 127.0.0.1:1234 with a key\n", `{"on":true,"program":"lmstudio","address":"127.0.0.1:1234","key":true}` + "\n"},
		{[]string{"set", "lmstudio", "--address", "[::1]:4321"}, "on lmstudio [::1]:4321\n", `{"on":true,"program":"lmstudio","address":"[::1]:4321","key":false}` + "\n"},
		{[]string{"set", "other", "--address", "127.0.0.1:8080", "--key-stdin", "--context", "65536", "--tools", "--images"}, "on other 127.0.0.1:8080 with a key, context 65536, tools, images\n", `{"on":true,"program":"other","address":"127.0.0.1:8080","key":true,"context":65536,"tools":true,"images":true}` + "\n"},
		{[]string{"set", "other", "--address", "127.0.0.1:8080"}, "on other 127.0.0.1:8080\n", `{"on":true,"program":"other","address":"127.0.0.1:8080","key":false}` + "\n"},
		{[]string{"off"}, "off\n", `{"on":false,"program":"","address":"","key":false}` + "\n"},
	} {
		if step.do != nil {
			if out := ok(step.do...); step.do[0] == "set" && (!strings.Contains(out, "sends all its content") || !strings.Contains(out, "taskto node model off")) {
				t.Errorf("%q does not say what it allows: %q", step.do, out)
			}
		}
		if got := ok("show"); got != step.show {
			t.Errorf("after %q: %q", step.do, got)
		}
		got := ok("show", "--json")
		if _, err := nodereport.Read[nodereport.Model](got); err != nil || got != step.json {
			t.Errorf("after %q: %q %v", step.do, got, err)
		}
	}
}

func TestSettingAnotherProgramSaysWhatTasktoCannotTell(t *testing.T) {
	m := modelRun{open: openTempState(t)}
	for _, tc := range []struct {
		args            []string
		cloud, toolless bool
	}{
		{[]string{"set", "ollama"}, false, false},
		{[]string{"set", "other", "--address", "127.0.0.1:8080"}, true, true},
		{[]string{"set", "other", "--address", "127.0.0.1:8080", "--tools"}, true, false},
	} {
		out, err := m.run(tc.args...)
		if err != nil || strings.Contains(out, "on to a cloud") != tc.cloud || strings.Contains(out, "Without --tools") != tc.toolless {
			t.Errorf("%q: %v %q", tc.args, err, out)
		}
	}
}

func TestTheModelCommandRefusesEverythingElse(t *testing.T) {
	opened := false
	m := modelRun{in: modelTestKey, open: func() (*nodes.NodeState, error) { opened = true; return nil, errors.New("not to be opened") }}
	refuse := func(m modelRun, args ...string) {
		t.Helper()
		if out, err := m.run(args...); err == nil || opened || out != "" || strings.Contains(err.Error(), modelTestKey) {
			t.Errorf("%q: %v, printed %q, state opened %v", args, err, out, opened)
		}
	}
	for _, args := range [][]string{
		nil, {"set"}, {"on"}, {"status"}, {"show", "x"}, {"show", "--json", "x"}, {"off", "x"}, {"set", "other"}, {"set", "other", "--tools"}, {"set", "elsewhere"}, {"set", "Ollama"}, {"set", "ollama", "127.0.0.1:1"}, {"set", "ollama", "--port", "1"},
		{"set", "ollama", "--key-stdin"}, {"set", "lmstudio", "--key", modelTestKey}, {"set", "lmstudio", "--key-stdin", modelTestKey},
		{"set", "ollama", "--address", "localhost:11434"}, {"set", "ollama", "--address", "192.0.2.1:11434"}, {"set", "ollama", "--address", "http://127.0.0.1:11434"}, {"set", "ollama", "--address", ""},
		{"set", "ollama", "--tools"}, {"set", "lmstudio", "--context", "40000"}, {"set", "lmstudio", "--images"},
		{"set", "other", "--address", "127.0.0.1:8080", "--context", "0"}, {"set", "other", "--address", "127.0.0.1:8080", "--context", "-1"}, {"set", "other", "--address", "127.0.0.1:8080", "--context", "many"},
		{"set", "other", "--address", "127.0.0.1:8080/v1"}, {"set", "other", "--address", "localhost:8080"}, {"set", "other", "--address", "192.0.2.1:8080"},
	} {
		refuse(m, args...)
	}
	for _, key := range []string{"", "\n", "short", modelTestKey + "\n" + modelTestKey, modelTestKey + " x", strings.Repeat("k", 2000)} {
		refuse(modelRun{open: m.open, in: key}, "set", "lmstudio", "--key-stdin")
	}
	refuse(modelRun{open: m.open, in: modelTestKey, typed: true}, "set", "lmstudio", "--key-stdin")
}

func TestTheNodeProgramServesModelsAndKnowsTheCommand(t *testing.T) {
	open := openTempState(t)
	state, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if withNodeModels(nodes.NodeOptions{}, state).Models == nil {
		t.Fatal("the node has no models")
	}
	if err := runNodeGate([]string{"model"}); err == nil || err.Error() != nodeModelUsage {
		t.Fatalf("taskto node model: %v", err)
	}
	pipe, end, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	_ = end.Close()
	saved := os.Stdin
	os.Stdin = pipe
	defer func() { os.Stdin = saved }()
	if c := nodeModelCommand(open); c.typed() || c.out != io.Writer(os.Stdout) {
		t.Fatal("a pipe counts as typed")
	}
}
