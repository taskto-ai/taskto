//go:build linux || darwin

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodes"
)

func openFolderState(t *testing.T) (func() (*nodes.NodeState, error), string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() (*nodes.NodeState, error) {
		root, err := os.OpenRoot(state)
		return &nodes.NodeState{Root: root, Path: state}, err
	}, home
}

func TestNodeFolderAddsListsAndRemoves(t *testing.T) {
	open, home := openFolderState(t)
	projects := filepath.Join(home, "Projects")
	if err := os.Mkdir(projects, 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runNodeFolders([]string{"add", projects, "--write", "--label", "Work"}, &out, open); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "read and write") || strings.Contains(out.String(), "waits in Settings") == false {
		t.Fatalf("%q", out.String())
	}
	out.Reset()
	if err := runNodeFolders([]string{"list"}, &out, open); err != nil {
		t.Fatal(err)
	}
	fields := strings.Split(strings.TrimSpace(out.String()), "\t")
	if len(fields) != 4 || fields[1] != "read-write" || fields[2] != "Work" || fields[3] != projects {
		t.Fatalf("%q", out.String())
	}
	if err := runNodeFolders([]string{"remove", fields[0]}, &out, open); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runNodeFolders([]string{"list"}, &out, open); err != nil || out.Len() != 0 {
		t.Fatalf("%q %v", out.String(), err)
	}
}

func TestNodeFolderIsReadOnlyUnlessAskedAndRefusesTheState(t *testing.T) {
	open, home := openFolderState(t)
	reference := filepath.Join(home, "Reference")
	if err := os.Mkdir(reference, 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runNodeFolders([]string{"add", reference}, &out, open); err != nil || !strings.Contains(out.String(), "read-only") {
		t.Fatalf("%q %v", out.String(), err)
	}
	if err := runNodeFolders([]string{"add", filepath.Join(home, "state"), "--write"}, &out, open); err == nil {
		t.Fatal("the node's state was shared")
	}
	if err := runNodeFolders([]string{"add", home, "--write"}, &out, open); err == nil {
		t.Fatal("the home that holds the node's state was shared")
	}
}

func TestNodeFolderRefusesWhatItDoesNotKnow(t *testing.T) {
	open, _ := openFolderState(t)
	for _, args := range [][]string{nil, {"add"}, {"add", "a", "b"}, {"list", "x"}, {"remove"}, {"remove", "a", "b"}, {"other"}, {"add", "--bogus", "/tmp"}, {"remove", "0123456789abcdef"}} {
		if err := runNodeFolders(args, &bytes.Buffer{}, open); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
