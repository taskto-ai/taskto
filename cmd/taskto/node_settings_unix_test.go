//go:build linux || darwin

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func openTempState(t *testing.T) func() (*nodes.NodeState, error) {
	t.Helper()
	dir := t.TempDir()
	return func() (*nodes.NodeState, error) {
		root, err := os.OpenRoot(dir)
		return &nodes.NodeState{Root: root, Path: dir}, err
	}
}

func TestNodeSettingsSetsShowsAndUnsets(t *testing.T) {
	open := openTempState(t)
	var out bytes.Buffer
	if err := runNodeSettings([]string{"set", "cli.workdir", "/srv/work"}, &out, open); err != nil {
		t.Fatal(err)
	}
	if err := runNodeSettings([]string{"show"}, &out, open); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "cli.workdir = /srv/work\n") || !strings.Contains(out.String(), "browser.chrome = not set\n") {
		t.Fatalf("%q", out.String())
	}
	if err := runNodeSettings([]string{"unset", "cli.workdir"}, &out, open); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runNodeSettings([]string{"show"}, &out, open); err != nil || !strings.Contains(out.String(), "cli.workdir = not set\n") {
		t.Fatalf("%q %v", out.String(), err)
	}
}

func TestNodeSettingsRefusesWhatItDoesNotKnow(t *testing.T) {
	open := openTempState(t)
	for _, args := range [][]string{nil, {"show", "x"}, {"set", "cli.workdir"}, {"set", "bogus", "1"}, {"unset"}, {"other"}, {"set", "browser.allow_lan", "maybe"}} {
		if err := runNodeSettings(args, &bytes.Buffer{}, open); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
