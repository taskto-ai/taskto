package pinned

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestTheRuntimeCannotGainPrivileges(t *testing.T) {
	euid = func() int { return 1000 }
	t.Cleanup(func() { euid = os.Geteuid })
	out, err := Run(context.Background(), Command{Argv: []string{"/bin/sh", "-c", "grep NoNewPrivs /proc/self/status"}, Dir: t.TempDir()})
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "1") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}
