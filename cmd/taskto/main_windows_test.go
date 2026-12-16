package main

import "testing"

func TestWindowsBuildRefusesServerAndHelpers(t *testing.T) {
	for _, args := range [][]string{nil, {"cli-worker"}, {"cli-helper"}, {"cli-approve"}, {"backup"}, {"agent-compact"}} {
		checkCommandRefusal(t, args, "taskto: this build cannot run on Windows yet\n")
	}
}
