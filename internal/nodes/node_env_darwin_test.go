package nodes

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestTheNodeKeepsNothingOfTheSessionsEnvironmentButAFixedPath(t *testing.T) {
	saved := os.Environ()
	t.Cleanup(func() {
		os.Clearenv()
		for _, entry := range saved {
			key, value, _ := strings.Cut(entry, "=")
			_ = os.Setenv(key, value)
		}
	})
	for _, entry := range []string{"GOGC=off", "GODEBUG=x=1", "DYLD_INSERT_LIBRARIES=/tmp/x.dylib", "HOME=/Users/p", "PATH=/Users/p/bin"} {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	if err := restrictNodeEnvironment(); err != nil {
		t.Fatal(err)
	}
	if got := os.Environ(); !slices.Equal(got, []string{"PATH=" + nodeSessionPath}) {
		t.Fatalf("the node's environment is %v", got)
	}
}
