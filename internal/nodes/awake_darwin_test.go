package nodes

import (
	"os"
	"strconv"
	"testing"
)

func TestOnAMacTheIdleSleepAssertionIsCaffeinateTiedToTheNodesPid(t *testing.T) {
	c := awakeCommandFor()
	want := []string{"-i", "-w", strconv.Itoa(os.Getpid())}
	if c.path != "/usr/bin/caffeinate" || len(c.args) != 3 || c.args[0] != want[0] || c.args[1] != want[1] || c.args[2] != want[2] {
		t.Fatalf("%s %v, want /usr/bin/caffeinate %v", c.path, c.args, want)
	}
}
