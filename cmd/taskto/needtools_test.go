package main

import "testing"

func TestNeedToolsSkipsLinuxOnlyToolsOffLinuxAndStaysStrictOnLinux(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		inCI  bool
		tool  string
		found bool
		want  toolOutcome
	}{
		{"flock on macOS in CI", "darwin", true, "flock", false, toolSkip},
		{"flock on macOS even when present", "darwin", true, "flock", true, toolSkip},
		{"flock on Linux in CI missing", "linux", true, "flock", false, toolFail},
		{"flock on Linux locally missing", "linux", false, "flock", false, toolSkip},
		{"flock on Linux present", "linux", true, "flock", true, toolUsable},
		{"bash on macOS in CI missing", "darwin", true, "bash", false, toolFail},
		{"bash on macOS present", "darwin", true, "bash", true, toolUsable},
	}
	for _, c := range cases {
		if got := toolOutcomeOf(c.goos, c.inCI, c.tool, c.found); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
