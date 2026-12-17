package nodes

import (
	"strings"
	"syscall"
	"testing"
)

func TestOnLinuxTheInhibitorBlocksIdleAndSleepInItsOwnGroupAndDiesWithTheNode(t *testing.T) {
	c := awakeCommandFor()
	line := c.path + " " + strings.Join(c.args, " ")
	for _, part := range []string{"/usr/bin/systemd-inhibit", "--what=idle:sleep", "--mode=block", "--who=taskto", "/usr/bin/sleep infinity"} {
		if !strings.Contains(line, part) {
			t.Errorf("%q is missing from %q", part, line)
		}
	}
	if c.attr == nil || !c.attr.Setpgid || c.attr.Pdeathsig != syscall.SIGTERM {
		t.Fatalf("the inhibitor must have its own process group and die with the node: %+v", c.attr)
	}
}
