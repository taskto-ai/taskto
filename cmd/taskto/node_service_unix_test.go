//go:build linux || darwin

package main

import (
	"errors"
	"testing"
)

func TestTheUserInstallTakesOnlyNoService(t *testing.T) {
	var got []bool
	record := func(noService bool) error { got = append(got, noService); return nil }
	for _, args := range [][]string{nil, {"--no-service"}} {
		if err := runUserNodeInstall(args, record); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("%v", got)
	}
	for _, bad := range [][]string{{"--user", "x"}, {"extra"}, {"--forget"}, {"--no-service=maybe"}} {
		if err := runUserNodeInstall(bad, func(bool) error { t.Fatal("ran"); return nil }); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestTheUserUninstallTakesOnlyForget(t *testing.T) {
	var got []bool
	record := func(forget bool) error { got = append(got, forget); return nil }
	for _, args := range [][]string{nil, {"--forget"}} {
		if err := runUserNodeUninstall(args, record); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("%v", got)
	}
	for _, bad := range [][]string{{"--no-service"}, {"extra"}} {
		if err := runUserNodeUninstall(bad, func(bool) error { t.Fatal("ran"); return nil }); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestTheUserDoctorTakesServerAndJSON(t *testing.T) {
	var server string
	var asJSON bool
	err := runUserNodeDoctor([]string{"--server", "https://taskto.example", "--json"}, func(s string, j bool) error { server, asJSON = s, j; return errors.New("failed") })
	if err == nil || server != "https://taskto.example" || !asJSON {
		t.Fatalf("%v %q %v", err, server, asJSON)
	}
	if err := runUserNodeDoctor([]string{"x"}, func(string, bool) error { return nil }); err == nil {
		t.Fatal("an argument was accepted")
	}
}

func TestOnlyInstallUninstallAndDoctorAreTheUserServiceCommands(t *testing.T) {
	for _, args := range [][]string{nil, {"serve"}, {"pair"}, {"run"}, {"supervise"}, {"gate"}, {"unpair"}, {"settings"}} {
		if handled, _ := runUserNodeService(args); handled {
			t.Errorf("%v was taken as a user service command", args)
		}
	}
}
