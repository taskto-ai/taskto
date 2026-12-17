package main

import (
	"strings"
	"testing"
)

func TestGateArgumentsNeedEveryHandleAndTheNames(t *testing.T) {
	good := strings.Fields("--pipe name --person S-1-5-21-1-2-3-1001 --request 4 --reply 8 --ready 12 --boot 16")
	a, err := parseGateArguments(good)
	if err != nil || a.pipe != "name" || a.request != 4 || a.reply != 8 || a.ready != 12 || a.boot != 16 {
		t.Fatalf("%+v %v", a, err)
	}
	for _, bad := range []string{
		"", "--pipe name", "--person x", "--pipe name --person x --request 4 --reply 8 --ready 12",
		"--pipe name --person x --request 0 --reply 8 --ready 12 --boot 16",
		"--pipe name --person x --request 4 --reply 8 --ready 12 --boot 16 extra",
		"--pipe name --person x --request 4 --reply 8 --ready 12 --boot 16 --other 1",
		"--pipe name --person x --request -1 --reply 8 --ready 12 --boot 16",
	} {
		if _, err := parseGateArguments(strings.Fields(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestGateRefusesHandlesThatAreNotPipes(t *testing.T) {
	if _, err := pipeFile(1<<20, "gate"); err == nil {
		t.Fatal("a handle that is not open was accepted")
	}
}

func TestProtectedNodeNeedsABootEvidenceWord(t *testing.T) {
	for _, bad := range [][]string{nil, {"--pipe", "x"}, {"--pipe", "x", "--previous", "maybe"}, {"--previous", "gone"}, {"--pipe", "x", "--previous", "gone", "extra"}} {
		if err := runProtectedNode(bad); err != errRunUsage {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
