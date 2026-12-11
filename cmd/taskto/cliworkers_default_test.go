package main

import "testing"

func TestCLIWorkersAreLocalByDefaultOnlyWhereTheServerCantActAsRoot(t *testing.T) {
	if got := defaultCLIWorkers(nil); got != "local" {
		t.Fatalf("an unprivileged server: %q, want local", got)
	}
	if got := defaultCLIWorkers([]string{"it runs as root"}); got != "off" {
		t.Fatalf("a privileged server: %q, want off", got)
	}
}
