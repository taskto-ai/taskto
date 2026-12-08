package main

import (
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/config"
)

func TestTheWorkingFolderLimitsAreTheDefaultsUntilSetAndAFileNeverPassesTheTotal(t *testing.T) {
	if got := cliFileLimits(config.Config{}); got != cliworker.DefaultFileLimits() {
		t.Fatalf("limits = %+v", got)
	}
	got := cliFileLimits(config.Config{CLIFilesMax: 10, CLIFilesBytes: 1 << 20, CLIFilesFile: 5 << 20, CLIFilesSeconds: 30})
	if got.Files != 10 || got.Bytes != 1<<20 || got.File != 1<<20 || got.Seconds != 30 {
		t.Fatalf("limits = %+v", got)
	}
}
