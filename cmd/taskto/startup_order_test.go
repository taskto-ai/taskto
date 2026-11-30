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
