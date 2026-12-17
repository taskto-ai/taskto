//go:build linux || darwin

package main

import (
	"errors"
	"testing"
)

func TestNodeUpdateTakesOnlyCheck(t *testing.T) {
	t.Parallel()
	var got []bool
	record := func(checkOnly bool) error {
		got = append(got, checkOnly)
		return nil
	}
	for _, args := range [][]string{{}, {"--check"}} {
		if err := runUserNodeUpdate(args, record); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if len(got) != 2 || got[0] || !got[1] {
		t.Errorf("calls = %v", got)
	}
	for _, args := range [][]string{{"--yes"}, {"v1.2.3"}, {"--check", "x"}, {"--version", "v1.2.3"}} {
		if err := runUserNodeUpdate(args, record); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if len(got) != 2 {
		t.Errorf("a refused command ran the update: %v", got)
	}
}

func TestNodeUpdateRefusesRootAndOnlyRootWhereTheProtectedNodeHasNoUpdate(t *testing.T) {
	t.Parallel()
	if err := refuseRootUpdate(0, []string{"update"}, false); !errors.Is(err, errNodeUpdateRoot) {
		t.Errorf("root: %v", err)
	}
	for _, tc := range []struct {
		euid        int
		args        []string
		rootUpdates bool
	}{
		{1000, []string{"update"}, false},
		{0, []string{"install"}, false},
		{0, nil, false},
		{0, []string{"update"}, true},
		{1000, []string{"update"}, true},
	} {
		if err := refuseRootUpdate(tc.euid, tc.args, tc.rootUpdates); err != nil {
			t.Errorf("%v: %v", tc, err)
		}
	}
}
