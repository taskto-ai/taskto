package nodes

import (
	"slices"
	"testing"
)

func TestTheDirectoriesAboveAPathAreEveryOneFromTheRootDown(t *testing.T) {
	for path, want := range map[string][]string{
		"/var/lib/taskto/node-gate":               {"/", "/var", "/var/lib", "/var/lib/taskto"},
		"/var/lib/taskto/node-gate/credential":    {"/", "/var", "/var/lib", "/var/lib/taskto", "/var/lib/taskto/node-gate"},
		"/usr/local/libexec/taskto/taskto":        {"/", "/usr", "/usr/local", "/usr/local/libexec", "/usr/local/libexec/taskto"},
		"/etc/systemd/system/taskto-node.service": {"/", "/etc", "/etc/systemd", "/etc/systemd/system"},
		"/file": {"/"},
	} {
		if got := rootAncestors(path); !slices.Equal(got, want) {
			t.Errorf("%s: %v", path, got)
		}
	}
}
