package main

import (
	"os"
	"strings"
	"testing"
)

func TestBoardReminderRecoveryRunsAfterAppJobKindsAreRegistered(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	registered := strings.Index(src, "appSvc.EnableReminders(scheduler)")
	recovered := strings.Index(src, "boardSvc.ReconcileReminders(ctx)")
	if registered < 0 || recovered < 0 {
		t.Fatalf("startup calls not found: app registration at %d, board recovery at %d", registered, recovered)
	}
	if recovered < registered {
		t.Fatal("board reminder recovery runs before the app job kinds are registered")
	}
}

func TestUnattendedTurnsAreFollowedOnlyWhenEveryKindIsReady(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	follows := strings.Index(src, "cliAccounts.StartUnattended()")
	if follows < 0 || strings.Count(src, "cliAccounts.StartUnattended()") != 1 {
		t.Fatal("StartUnattended isn't called once")
	}
	for _, ready := range []string{"cliAccounts.SetUnattended(", "convs.SetChildLogins(", "convs.EnableChildren(", "routineSvc.Enable(", "routineSvc.Reconcile("} {
		if at := strings.LastIndex(src, ready); at < 0 || at > follows {
			t.Errorf("the turns are followed before %s...)", ready)
		}
	}
}
