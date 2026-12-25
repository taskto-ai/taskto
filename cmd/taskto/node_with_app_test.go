//go:build linux || darwin || windows

package main

import (
	"slices"
	"testing"
)

func TestOnlyTheFirstWordSaysTheAppStartedTheNode(t *testing.T) {
	for _, c := range []struct {
		args, rest []string
		app        bool
	}{
		{nil, nil, false},
		{[]string{withAppFlag}, []string{}, true},
		{[]string{withAppFlag, "-x"}, []string{"-x"}, true},
		{[]string{"-x", withAppFlag}, []string{"-x", withAppFlag}, false},
	} {
		if rest, app := servesTheApp(c.args); app != c.app || !slices.Equal(rest, c.rest) {
			t.Errorf("%q: %q %v", c.args, rest, app)
		}
	}
}
