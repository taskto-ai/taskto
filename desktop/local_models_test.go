package main

import (
	"errors"
	"strings"
	"testing"
)

const testModelKey = "the-key-of-the-test-0001"

func TestTheModelsKeyGoesByStandardInputOnly(t *testing.T) {
	panel, seen := says(t, "")
	if err := panel.SetLocalModel("lmstudio", "127.0.0.1:1234", testModelKey, 0, false, false); err != nil {
		t.Fatal(err)
	}
	if err := panel.SetLocalModel("ollama", "[::1]:11434", "", 0, false, false); err != nil {
		t.Fatal(err)
	}
	if err := panel.SetLocalModel("other", "127.0.0.1:8080", testModelKey, 65536, true, true); err != nil {
		t.Fatal(err)
	}
	if err := panel.SetLocalModel("other", "127.0.0.1:8080", "", 0, true, false); err != nil {
		t.Fatal(err)
	}
	if err := panel.TurnOffLocalModel(); err != nil {
		t.Fatal(err)
	}
	want := "node model set lmstudio --address 127.0.0.1:1234 --key-stdin\n" + testModelKey + "\nnode model set ollama --address [::1]:11434\nnode model set other --address 127.0.0.1:8080 --key-stdin --context 65536 --tools --images\n" + testModelKey + "\nnode model set other --address 127.0.0.1:8080 --tools\nnode model off\n"
	if seen() != want {
		t.Fatalf("it ran %q", seen())
	}
	if _, log := panel.client.snapshot(); strings.Contains(strings.Join(log, "\n"), testModelKey) {
		t.Fatal("the log has the key")
	}
}

func TestAModelAddressOrKeyThatCannotBeRunsNothing(t *testing.T) {
	panel, seen := says(t, "")
	for _, c := range []struct {
		program, address, key string
		context               int64
		tools                 bool
		want                  error
	}{
		{"jan", "127.0.0.1:1", "", 0, false, errModelProgram},
		{"--json", "127.0.0.1:1", "", 0, false, errModelProgram},
		{"ollama", "localhost:11434", "", 0, false, errModelAddress},
		{"ollama", "192.0.2.1:11434", "", 0, false, errModelAddress},
		{"ollama", "http://127.0.0.1:11434", "", 0, false, errModelAddress},
		{"ollama", "127.0.0.1:11434", testModelKey, 0, false, errModelKey},
		{"lmstudio", "127.0.0.1:1234", "short", 0, false, errModelKey},
		{"lmstudio", "127.0.0.1:1234", testModelKey + "\nmore", 0, false, errModelKey},
		{"other", "", "", 0, false, errModelAddress},
		{"other", "127.0.0.1:8080", "", -1, true, errModelContext},
		{"other", "127.0.0.1:8080", "", 1<<40 + 1, false, errModelContext},
		{"lmstudio", "127.0.0.1:1234", "", 65536, false, errModelProgram},
		{"ollama", "127.0.0.1:11434", "", 0, true, errModelProgram},
	} {
		if err := panel.SetLocalModel(c.program, c.address, c.key, c.context, c.tools, false); !errors.Is(err, c.want) {
			t.Errorf("%s %s: %v", c.program, c.address, err)
		}
	}
	if seen() != "" {
		t.Fatalf("it ran %q", seen())
	}
}
