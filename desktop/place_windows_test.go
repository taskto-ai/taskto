package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

func installedApp(t *testing.T, version string) string {
	t.Helper()
	local := t.TempDir()
	dir := filepath.Join(local, "Programs", "taskto-desktop")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range installedFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+version), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return local
}

func TestWhichWindowsInstallRuns(t *testing.T) {
	local := installedApp(t, "1")
	env := func(string) string { return local }
	dir := filepath.Join(local, "Programs", "taskto-desktop")
	if at := findPlace(filepath.Join(dir, "taskto-desktop.exe"), env); at != (place{kind: update.AppSetup, target: dir}) {
		t.Errorf("%+v", at)
	}
	if at := findPlace(filepath.Join(local, "taskto-desktop.exe"), env); at.kind != "" {
		t.Errorf("%+v", at)
	}
	if err := os.Remove(filepath.Join(dir, uninstaller)); err != nil {
		t.Fatal(err)
	}
	if at := findPlace(filepath.Join(dir, "taskto-desktop.exe"), env); at.kind != "" {
		t.Errorf("a folder no installer made: %+v", at)
	}
}

func TestTheEarlierProgramsAreKeptWhole(t *testing.T) {
	dir := filepath.Join(installedApp(t, "1"), "Programs", "taskto-desktop")
	folder := updateFolder(t.TempDir())
	if err := prepareUpdate(t.Context(), journal{Target: dir}, folder); err != nil {
		t.Fatal(err)
	}
	for _, name := range installedFiles {
		if data, err := os.ReadFile(filepath.Join(folder.previous(), name)); err != nil || string(data) != name+"1" {
			t.Errorf("%s: %q %v", name, data, err)
		}
	}
}

func TestAProgramInUseIsNotReplaced(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := waitUntilFree(dir, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(dir, "taskto.exe")); err != nil {
		t.Skipf("this account can't make links: %v", err)
	}
	if err := waitUntilFree(dir, time.Millisecond); !errors.Is(err, reasonFilesBusy) {
		t.Fatalf("a running program counts as free: %v", err)
	}
}

func TestADiskWithNoRoomForTheInstallerIsNoticed(t *testing.T) {
	if dir := t.TempDir(); lacksRoom(dir, 1) || !lacksRoom(dir, 1<<62) {
		t.Error("the free room isn't read")
	}
}

func TestTheWindowsAppStartsAgainAsTheProgramThePersonStarted(t *testing.T) {
	const link = "taskto://pair"
	for _, tc := range []struct {
		kind update.AppKind
		link string
		want []string
	}{
		{update.AppSetup, link, []string{"self", "--", link}},
		{update.AppSetup, "", []string{"self"}},
		{"", link, []string{"self", "-taskto", "client", "--", link}},
	} {
		if program, args := commandAgain(place{kind: tc.kind}, "self", "client", tc.link); !slices.Equal(append([]string{program}, args...), tc.want) {
			t.Errorf("%s %q, want %q", program, args, tc.want)
		}
	}
}
