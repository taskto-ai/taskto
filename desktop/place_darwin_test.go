package main

import (
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/nodes/update"
)

func TestWhichMacAppRuns(t *testing.T) {
	none := func(string) string { return "" }
	dir := filepath.Join(t.TempDir(), "taskto.app")
	if at := findPlace(dir+"/"+bundleProgram, none); at.kind != update.AppDmg || at.target != dir || at.problem != reasonNotWritable {
		t.Errorf("an app that isn't there: %+v", at)
	}
	moved := "/private/var/folders/x/T/AppTranslocation/1-2/d/taskto.app"
	if at := findPlace(moved+"/"+bundleProgram, none); at.problem != reasonTranslocated {
		t.Errorf("%+v", at)
	}
	if at := findPlace("/usr/local/bin/taskto-desktop", none); at.kind != "" {
		t.Errorf("%+v", at)
	}
}

func TestWhoSignedAnApp(t *testing.T) {
	identifier, team := readSignature("Executable=/a\nIdentifier=ai.taskto.desktop\nTeamIdentifier=not set\n")
	if identifier != bundleID || team != "" {
		t.Errorf("%q %q", identifier, team)
	}
	if _, team := readSignature("Identifier=x\nTeamIdentifier=ABCDE12345\n"); team != "ABCDE12345" {
		t.Errorf("%q", team)
	}
}
