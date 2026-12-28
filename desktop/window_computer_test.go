package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeStatus(t *testing.T, panel *Panel, server, node string) {
	t.Helper()
	status := fmt.Sprintf(`{"server":%q,"tunnel":"connected","written":%q%s}`, server, time.Now().UTC().Format(time.RFC3339), node)
	if err := os.WriteFile(filepath.Join(panel.stateDir, "status.json"), []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTheAppNamesItsComputerOnlyForTheServerItIsPairedWith(t *testing.T) {
	for name, c := range map[string]struct {
		paired       bool
		server, node string
		want         string
	}{
		"its own server":           {true, ownServer, `,"node":12`, "12"},
		"another server":           {true, "https://b.example", `,"node":12`, computerNone},
		"another port":             {true, ownServer + ":8443", `,"node":12`, computerNone},
		"not paired":               {false, ownServer, `,"node":12`, computerNone},
		"an older node":            {true, ownServer, "", computerUnknown},
		"a node that names none":   {true, ownServer, `,"node":0`, computerUnknown},
		"a status with no server":  {true, "", `,"node":12`, computerUnknown},
		"a status that is no JSON": {true, ownServer, `,"node":"x"`, computerUnknown},
	} {
		panel := testPanel(t, nil)
		if c.paired {
			markPaired(t, panel)
		}
		writeStatus(t, panel, c.server, c.node)
		if got := panel.computerOn(ownServer); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestTheWindowIsToldItsComputerOnceAndAgainWhenItChanges(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv(fakeMode, "window")
	t.Setenv(fakeSeen, seen)
	panel := testPanel(t, nil)
	markPaired(t, panel)
	writeStatus(t, panel, ownServer, `,"node":12`)
	window := &tasktoWindow{program: os.Args[0], output: io.Discard, here: panel.computerOn}
	t.Cleanup(window.close)
	window.sayComputer()
	if err := window.open(ownServer); err != nil {
		t.Fatal(err)
	}
	window.sayComputer()
	writeStatus(t, panel, ownServer, "")
	window.sayComputer()
	writeStatus(t, panel, "https://b.example", `,"node":12`)
	window.sayComputer()
	window.sayComputer()
	if err := window.open("https://b.example"); err != nil {
		t.Fatal(err)
	}
	window.close()
	data, _ := os.ReadFile(seen)
	want := []string{"-window " + ownServer, "computer 12", "computer ", "computer none", "end", "-window https://b.example", "computer 12", "end"}
	if got := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestOnlyAComputersNumberReachesThePageAndOnlyItsOwnServers(t *testing.T) {
	var ran []string
	computer := &pageComputer{policy: windowPolicy{ownServer}, run: func(script string) { ran = append(ran, script) }}
	computer.show()
	orders := "computer 12\ncomputer none\ncomputer \n"
	for _, bad := range []string{"0", "-1", "012", "1.5", "12 ", " 12", "None", `1")`, `");alert(1)//`, "12345678901234567890"} {
		orders += "computer " + bad + "\n"
	}
	followOrders(strings.NewReader(orders+"computers 3\ncomputer\n"), func() { t.Error("shown") }, func(path string) { t.Errorf("opened %q", path) }, computer.set, func() {})
	computer.show()
	own := func(change string) string {
		return `(() => { const { port1, port2 } = new MessageChannel(); port1.onmessage = () => { port1.close(); if (location.origin === "https://a.example") document.documentElement.` + change + ` }; port2.postMessage(0) })()`
	}
	want := []string{own(`setAttribute("data-taskto-computer", "12")`), own(`setAttribute("data-taskto-computer", "none")`), own(`removeAttribute("data-taskto-computer")`), own(`removeAttribute("data-taskto-computer")`)}
	if !slices.Equal(ran, want) {
		t.Fatalf("%q", ran)
	}
}
