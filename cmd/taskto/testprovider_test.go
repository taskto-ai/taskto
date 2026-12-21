package main

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestTheServerDoesNotLinkTheTestProviderTheFakeCLIsOrTheLoadHarness(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool isn't installed")
	}
	for _, fake := range []string{
		"taskto.ai/taskto/internal/integrations/testprovider",
		"taskto.ai/taskto/internal/directory/testgoogle",
		"taskto.ai/taskto/internal/loadtest",
		"taskto.ai/taskto/internal/cliworker/clitest",
	} {
		t.Run(fake[strings.LastIndex(fake, "/")+1:], func(t *testing.T) { checkNotLinked(t, fake) })
	}
}

func checkNotLinked(t *testing.T, fake string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	goList := func(goos string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "go", append([]string{"list"}, args...)...)
		cmd.Env = append(cmd.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list %v (GOOS=%s): %v\n%s", args, goos, err, out)
		}
		return string(out)
	}

	for _, goos := range []string{"linux", "darwin", "windows"} {
		deps := goList(goos, "-deps", "-f", "{{.ImportPath}}", ".")
		if !strings.Contains(deps, "taskto.ai/taskto/internal/integrations\n") || !strings.Contains(deps, "taskto.ai/taskto/internal/directory\n") {
			t.Fatalf("GOOS=%s: the list of the server's packages is missing the integrations or directory package: the check proves nothing", goos)
		}
		if strings.Contains(deps, fake+"\n") {
			importers := goList(goos, "-f", `{{.ImportPath}}: {{join .Imports " "}}`, "../../...")
			var who []string
			for _, line := range strings.Split(importers, "\n") {
				pkg, imports, _ := strings.Cut(line, ":")
				if pkg != fake && strings.Contains(imports, fake) {
					who = append(who, pkg)
				}
			}
			t.Errorf("GOOS=%s: the server's binary links %s, imported by %v", goos, fake, who)
		}
	}
}
