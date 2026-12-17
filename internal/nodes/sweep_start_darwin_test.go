package nodes

import (
	"testing"
)

func recordedStartTime(t *testing.T, pid int) string {
	t.Helper()
	start, err := processStartTime(int32(pid))
	if err != nil {
		t.Fatal(err)
	}
	return start
}
