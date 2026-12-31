package main

import (
	"os/exec"
	"strings"
	"testing"
)

var allowedServerPackages = map[string]bool{
	"cmd/taskto-load":                    true,
	"internal/loadtest":                  true,
	"internal/cliworker":                 true,
	"internal/cliworker/clitest":         true,
	"internal/cliworker/opencodeacp":     true,
	"internal/cliowner":                  true,
	"internal/browser":                   true,
	"internal/nodejobs":                  true,
	"internal/nodeactivity":              true,
	"internal/winsec":                    true,
	"internal/hostaddr":                  true,
	"internal/homewire":                  true,
	"internal/ownport":                   true,
	"internal/privcheck":                 true,
	"internal/ptyio":                     true,
	"internal/lockfile":                  true,
	"internal/auth":                      true,
	"internal/access":                    true,
	"internal/knowledge":                 true,
	"internal/quota":                     true,
	"internal/db/dbguard":                true,
	"internal/secretscan":                true,
	"internal/whiteboard/scene":          true,
	"internal/whiteboard/shapes":         true,
	"internal/apierr":                    true,
	"internal/audit":                     true,
	"internal/retention":                 true,
	"internal/currency":                  true,
	"internal/egress":                    true,
	"internal/mail":                      true,
	"internal/ratelimit":                 true,
	"internal/serverkey":                 true,
	"internal/suspension":                true,
	"internal/inbound":                   true,
	"internal/integrations/testprovider": true,
}

func TestTheLoadToolLinksOnlyWhatTheFakeCLIsNeed(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool isn't installed")
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		path, ok := strings.CutPrefix(dep, "taskto.ai/taskto/")
		if !ok {
			continue
		}
		if !allowedServerPackages[path] {
			t.Errorf("the load tool links %s, which is not on the list of what the fake CLIs need", path)
		}
	}
}
