//go:build linux || darwin

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/nodereport"
)

func TestFoldersTerminalAndSettingsAnswerInJSON(t *testing.T) {
	open, home := openFolderState(t)
	folder := filepath.Join(home, "a\tb")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	read := func(run func(*bytes.Buffer) error) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(&out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	list := func(out *bytes.Buffer) error { return runNodeFolders([]string{"list", "--json"}, out, open) }
	if got := read(list); got != `{"folders":[]}`+"\n" {
		t.Fatalf("no folders: %q", got)
	}
	read(func(out *bytes.Buffer) error {
		return runNodeFolders([]string{"add", folder, "--label", "Work"}, out, open)
	})
	folders, err := nodereport.Read[nodereport.Folders](read(list))
	if err != nil || len(folders.Folders) != 1 || folders.Folders[0].Path != folder || folders.Folders[0].Mode != nodereport.ReadOnly || folders.Folders[0].Label != "Work" {
		t.Fatalf("%+v %v", folders, err)
	}
	status := func(out *bytes.Buffer) error { return runNodeTerminal([]string{"status", "--json"}, out, open) }
	if got := read(status); got != `{"on":false,"shell":""}`+"\n" {
		t.Fatalf("off: %q", got)
	}
	read(func(out *bytes.Buffer) error { return runNodeTerminal([]string{"on"}, out, open) })
	if got := read(status); got != `{"on":true,"shell":""}`+"\n" {
		t.Fatalf("on: %q", got)
	}
	read(func(out *bytes.Buffer) error {
		return runNodeSettings([]string{"set", "cli.tunnel_grace", "5"}, out, open)
	})
	want := `{"settings":[{"key":"browser.chrome","value":""},{"key":"browser.allow_lan","value":"false"},{"key":"cli.workdir","value":""},` +
		`{"key":"cli.allow_unprompted","value":"false"},{"key":"cli.tunnel_grace","value":"5"},{"key":"cli.keep_awake","value":"on"},` +
		`{"key":"files.max_upload","value":""},{"key":"files.max_staging","value":""},{"key":"home.allow_lan","value":"false"},` +
		`{"key":"home.allow_ports","value":""},{"key":"updates","value":""}]}` + "\n"
	if got := read(func(out *bytes.Buffer) error { return runNodeSettings([]string{"show", "--json"}, out, open) }); got != want {
		t.Fatalf("settings: %s", got)
	}
}
